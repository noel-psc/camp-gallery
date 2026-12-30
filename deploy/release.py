"""Controller for the existing camp Compose service."""
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import shlex
import shutil
import stat
import subprocess
import sys
import tarfile
import tempfile
import time
import zlib

ROOT = Path(__file__).resolve().parents[1]
SHA = r'[0-9a-f]{40}'
DIGEST = r'sha256:[0-9a-f]{64}'
SOURCES = ('Dockerfile', '.dockerignore', 'go.mod', 'go.sum', 'package.json', 'pnpm-lock.yaml',
           'pnpm-workspace.yaml', 'tsconfig.json', 'frontend', 'web', 'cmd', 'internal',
           'tests/js', 'scripts/collaborative_plan.mjs', 'deploy/backup-db.py')
# Use the committed build stages for the same short Go and JS gates as Camp CI.
CHECKS = '''
FROM frontend AS check-js
COPY web/static ./web/static
COPY tests/js ./tests/js
COPY scripts/collaborative_plan.mjs ./scripts/
RUN pnpm typecheck && node --test tests/js/test_*.js && touch /js-ok
FROM build AS check-go
RUN apk add --no-cache python3 gnupg
COPY deploy/backup-db.py ./deploy/
COPY --from=check-js /js-ok /js-ok
ENV CGO_ENABLED=0 GOMAXPROCS=2
RUN go vet ./... && go test -short ./...
'''


class Refused(Exception):
    pass


def require(ok, message):
    if not ok:
        raise Refused(message)


def run(*args, **options):
    return subprocess.run(args, stdin=subprocess.DEVNULL, capture_output=True,
                          check=True, **options).stdout


def git(*args):
    return run('git', '--no-replace-objects', *args, cwd=ROOT,
               env={'PATH': os.environ['PATH'], 'GIT_NO_LAZY_FETCH': '1',
                    'GIT_CONFIG_NOSYSTEM': '1', 'GIT_CONFIG_GLOBAL': os.devnull}).decode().strip()


def resolve(value):
    require(re.fullmatch('[a-fA-F0-9]{7,40}', value), '请提供 7–40 位明确提交号')
    revision = git('rev-parse', '--disambiguate=' + value.lower())
    require(re.fullmatch(SHA, revision) and git('cat-file', '-t', revision) == 'commit',
            '本地找不到唯一的目标提交')
    return revision


def build(tmp, revision):
    src = tmp / 'src'
    src.mkdir()
    archive = tmp / 'source.tar'
    git('archive', '--output=' + str(archive), revision, '--', *SOURCES)
    with tarfile.open(archive) as files:
        for member in files:
            require((member.isfile() or member.isdir()) and not any(
                p.startswith('.env') or p in ('backups', 'uploads', '.git') for p in Path(member.name).parts),
                '构建目录包含链接或私有文件')
            files.extract(member, src, filter='data')
    # Only the public test inputs above are present, even when the checkout is dirty.
    check = src / 'Checkfile'
    check.write_text((src / 'Dockerfile').read_text() + CHECKS)
    with (src / '.dockerignore').open('a') as ignore:
        ignore.write('\n!tests\n!tests/js\n!tests/js/**\n')
    env = {k: os.environ[k] for k in ('PATH', 'HOME', 'XDG_RUNTIME_DIR', 'TMPDIR') if k in os.environ}
    env['DOCKER_CONFIG'] = str(tmp)
    auth = tmp / 'config.json'
    auth.write_text('{"auths":{}}')
    if shutil.which('podman'):
        engine = ['podman']
        sock = Path(os.environ.get('XDG_RUNTIME_DIR', f'/run/user/{os.getuid()}')) / 'podman/podman.sock'
        if sock.is_absolute() and sock.exists():
            info = sock.lstat()
            require(stat.S_ISSOCK(info.st_mode) and info.st_uid == os.getuid(), '本机容器连接不可信')
            engine.extend(['--remote', '--url', 'unix://' + str(sock)])
        builder = [*engine, 'build', '--authfile', str(auth), '--format', 'docker', '--http-proxy=false']
    else:
        engine = ['docker']
        builder = [*engine, 'buildx', 'build', '--load']
    builder.extend(['--platform', 'linux/amd64'])
    try:
        run(*builder, '-f', 'Checkfile', '--target', 'check-go', '.', cwd=src, env=env)
        check.unlink()
        iid = tmp / 'image-id'
        run(*builder, '-f', 'Dockerfile', '--label', 'org.opencontainers.image.revision=' + revision,
            '--iidfile', str(iid), '.', cwd=src, env=env)
        image = 'sha256:' + iid.read_text().strip().removeprefix('sha256:')
    except (OSError, subprocess.SubprocessError):
        raise Refused('隔离检查或镜像构建失败，未推送') from None
    require(re.fullmatch(DIGEST, image), '缺少有效的本地镜像标识')
    return engine, image


def publish(tmp, registry, revision, engine, image):
    # No concurrent builder can silently move a tag between push and verification.
    ref = registry + '/noel-dev/camp-gallery:' + revision + '-' + secrets.token_hex(8)
    try:
        if engine[0] == 'podman':
            outfile = tmp / 'digest'
            run(*engine, 'push', '--format=v2s2', '--tls-verify=true', '--digestfile', str(outfile), image, 'docker://' + ref)
            digest = outfile.read_text().strip() if outfile.exists() else ''
            raw = run('skopeo', 'inspect', '--tls-verify=true', '--raw', 'docker://' + ref, timeout=45)
            manifest = json.loads(raw)
            actual = 'sha256:' + hashlib.sha256(raw).hexdigest()
            require((not digest or digest == actual) and isinstance(manifest, dict) and manifest.get('schemaVersion') == 2
                    and isinstance(manifest.get('config'), dict) and manifest['config'].get('digest') == image,
                    '仓库镜像与验收镜像不一致，未请求切换')
            digest = actual
        else:
            run('docker', 'tag', image, ref)
            output = run('docker', 'push', ref).decode()
            digest, = re.findall(r'\bdigest: (' + DIGEST + r')\b', output)
    except (OSError, ValueError, subprocess.SubprocessError):
        raise Refused('镜像推送未确认，未请求服务器切换') from None
    require(re.fullmatch(DIGEST, digest), '无法确认仓库摘要，未请求服务器切换')
    return digest


def target():
    lines = []
    for name in ('.config/shell/aliases', '.bashrc.d/aliases.sh'):
        file = Path.home() / name
        if file.is_file():
            lines.extend(line.strip() for line in file.read_text().splitlines()
                         if line.strip().startswith('alias sshali='))
    error = '需要唯一、静态的非 root Workbench sshali 别名'
    require(len(lines) == 1, error)
    try:
        _, alias = shlex.split(lines[0], comments=True)
        parts = shlex.split(alias.removeprefix('sshali='))
    except ValueError:
        raise Refused(error) from None
    require(len(parts) == 8 and parts[:3] == ['workbench', 'connect', '--instance-id']
            and re.fullmatch('i-[a-zA-Z0-9]+', parts[3]) and parts[4] == '--region'
            and re.fullmatch('[a-z]+-[a-z0-9-]+', parts[5]) and parts[6] in ('-u', '--user-name')
            and re.fullmatch('[a-z_][a-z0-9_-]*', parts[7]) and parts[7] != 'root', error)
    return ['--instance-id', parts[3], '--region', parts[5], '-u', parts[7]]


RUNNING = ('queued', 'pulling', 'backup', 'switching')
RECEIPT = {
    'job': 'none|[0-9a-f]{32}', 'target': 'unknown|' + SHA, 'digest': 'unknown|' + DIGEST,
    'current': 'unknown|' + SHA, 'current_digest': 'unknown|' + DIGEST,
    'phase': '|'.join((*RUNNING, 'healthy', 'legacy', 'drift', 'interrupted', 'manual', 'failed', 'recheck')),
    'health': 'healthy|stopped|unknown|starting|unhealthy',
    'retention': 'normal|check',
    **dict.fromkeys(('token', 'site', 'registry'), 'none|[0-9a-f]{64}'),
}
UNKNOWN = '未收到唯一有效的服务器回执。请先运行 just status，勿重复发布'


class Host:
    def __init__(self):
        self.flags = target()
        source = Path(__file__).with_name('host.py').read_bytes()
        encoded = base64.b64encode(zlib.compress(source, 9)).decode()
        self.code = (f'import zlib,base64,sys;source=zlib.decompress(base64.b64decode("{encoded}"));'
                     'exec(source);control(source,*sys.argv[1:])')

    def call(self, *args):
        nonce = secrets.token_hex(16)
        script = 'cd /opt/camp-gallery && ' + shlex.join([
            'sudo', '-n', '/usr/bin/python3', '-IB', '-c', self.code, nonce, *args])
        require(len(script.encode()) <= 8000, '发布程序超过 Workbench 单次命令安全长度，未发送')
        try:
            output = run('workbench', 'exec', *self.flags, '--timeout', '45', '-c', script, timeout=75)
            marker = 'CAMP-' + nonce + ' '
            line, = [s for s in output.decode().splitlines() if s.startswith(marker)]
            view = json.loads(line[len(marker):])
        except (OSError, ValueError, subprocess.SubprocessError):
            raise Refused(UNKNOWN) from None
        require(isinstance(view, dict) and view.keys() == RECEIPT.keys() and all(
            isinstance(view[k], str) and re.fullmatch(pattern, view[k]) for k, pattern in RECEIPT.items()), UNKNOWN)
        return view


def fingerprint(value):
    return hashlib.sha256(value.encode()).hexdigest()


def public(url):
    try:
        result = run('curl', '-q', '--silent', '--max-time', '15', '--proto', '=https',
                     '--write-out', '\\n%{response_code}', url + '/healthz', timeout=20)
        body, status = result.strip().rsplit(b'\n', 1)
        data = json.loads(body)
        return status == b'200' and isinstance(data, dict) and data.get('status') == 'ok' and bool(data.get('version'))
    except (OSError, ValueError, subprocess.SubprocessError):
        return False


def show(view, external='pending'):
    print(' '.join(f'{k}={view[k]}' for k in ('job', 'phase', 'target', 'digest', 'current', 'current_digest', 'health'))
          + f" https={external} business=manual retention={view['retention']}", flush=True)


def verify(host, view, url):
    if view['token'] == 'none' or view['site'] != fingerprint(url):
        show(view)
        raise Refused('现网或任务状态未确认，请先核对服务器和数据卷')
    passed = public(url)
    require(host.call('status') == view, '验收期间服务器状态变化，请运行 just status')
    show(view, 'ok' if passed else 'failed')
    require(passed, '公网 HTTPS 验收失败，保留现网。请复验同一提交')


def main(command='', *args):
    require(command in ('check', 'deploy', 'status') and len(args) == (command != 'status'),
            '请使用 just deploy-check、just deploy 或 just status')
    revision = resolve(args[0]) if args else None
    if command == 'check':
        with tempfile.TemporaryDirectory(prefix='camp-') as tmp:
            build(Path(tmp), revision)
        print(f'隔离检查通过，提交 {revision}')
        return
    url = os.environ.get('CAMP_PUBLIC_URL', '').rstrip('/')
    if command == 'deploy':
        require(re.fullmatch('https://[a-z0-9.-]+', url), '请配置正式 HTTPS 根地址 CAMP_PUBLIC_URL')
    host = Host()
    view = host.call('status')
    if command == 'status':
        if not re.fullmatch('https://[a-z0-9.-]+', url) or view['site'] != fingerprint(url):
            show(view)
            raise Refused('公网验收待确认，请核对任务状态和 CAMP_PUBLIC_URL')
        verify(host, view, url)
        require(view['phase'] != 'failed', '上次发布在切换前失败，当前仍为原版本')
        return
    if view['phase'] == 'recheck' and view['target'] == revision and view['site'] == fingerprint(url):
        view = host.call('verify', view['job'], revision)
    if view['current'] == revision:
        return verify(host, view, url)
    if view['token'] == 'none':
        show(view)
        raise Refused('已有任务或状态不明，请先运行 just status 核实')
    registry = os.environ.get('ACR_REGISTRY', '')
    require(re.fullmatch('[a-z0-9.-]+', registry) and view['registry'] == fingerprint(registry)
            and view['site'] == fingerprint(url), '请核对 ACR_REGISTRY 和 CAMP_PUBLIC_URL 与现网是否一致')
    with tempfile.TemporaryDirectory(prefix='camp-') as directory:
        tmp = Path(directory)
        engine, image = build(tmp, revision)
        require(host.call('status') == view, '构建期间现网已变化，请先运行 just status')
        digest = publish(tmp, registry, revision, engine, image)
    job = secrets.token_hex(16)
    print(f'job={job} target={revision} digest={digest}', flush=True)
    view = host.call('submit', view['token'], job, revision, digest, image)
    deadline = time.monotonic() + 900
    while True:
        require(view['job'] == job and view['target'] == revision and view['digest'] == digest, UNKNOWN)
        if view['phase'] not in RUNNING:
            break
        require(time.monotonic() < deadline, '服务器仍在处理，请通过 just status 查询')
        view = host.call('status')
        if view['phase'] in RUNNING:
            time.sleep(2)
    if view['phase'] != 'healthy' or view['current'] != revision or view['current_digest'] != digest:
        show(view)
        raise Refused('服务器未确认新版本，请核对回执、备份和数据卷')
    verify(host, view, url)


if __name__ == '__main__':
    try:
        main(*sys.argv[1:])
    except Refused as exc:
        sys.exit(str(exc))
    except (OSError, ValueError, subprocess.SubprocessError, tarfile.TarError):
        sys.exit('无法完成发布检查，请核实本地工具与目标提交')
