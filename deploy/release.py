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
           'pnpm-workspace.yaml', 'tsconfig.json', 'frontend', 'web', 'cmd', 'internal')
MAIN = 'refs/heads/main'
ORIGIN = (r'(?:https://github\.com(?::443)?/|git@github\.com:|ssh://git@github\.com(?::22)?/'
          r'|ssh://git@ssh\.github\.com:443/)noel-psc/camp-gallery(?:\.git)?/?')
TOOLS = ('justfile', 'deploy/release.py', 'deploy/host.py')
PROTECTED = ('docker-compose.yml', 'docker-compose.build.yml', '.env.example', 'internal/database')


class Refused(Exception):
    pass


def require(ok, message):
    if not ok:
        raise Refused(message)


def run(*args, **options):
    return subprocess.run(args, stdin=subprocess.DEVNULL, capture_output=True,
                          check=True, **options).stdout


def git(*args, transport=False, timeout=30):
    env = {'PATH': os.environ['PATH'], 'GIT_NO_LAZY_FETCH': '1', 'GIT_GRAFT_FILE': os.devnull,
           'GIT_TERMINAL_PROMPT': '0', 'GIT_ASKPASS': '', 'SSH_ASKPASS': ''}
    if transport:
        env.update({k: os.environ[k] for k in ('HOME', 'XDG_CONFIG_HOME', 'XDG_RUNTIME_DIR', 'SSH_AUTH_SOCK')
                    if k in os.environ})
        env['GIT_SSH_COMMAND'] = 'ssh -o BatchMode=yes -o UpdateHostKeys=no -o StrictHostKeyChecking=yes'
    else:
        env.update(GIT_CONFIG_NOSYSTEM='1', GIT_CONFIG_GLOBAL=os.devnull)
    try:
        return run('git', '--no-replace-objects', '-c', 'core.hooksPath=/dev/null', '-c',
                   'http.followRedirects=false', *args, cwd=ROOT, env=env, timeout=timeout).decode(errors='replace')
    except (OSError, subprocess.SubprocessError):
        raise Refused('无法核对 GitHub 远端 main，请检查 origin 和网络' if transport else
                      '无法核对本机 Git 历史，请先取得完整的提交记录') from None


def check_origin():
    configured = git('config', '--null', '--get-all', 'remote.origin.url', transport=True)
    effective = git('remote', 'get-url', '--all', 'origin', transport=True)
    require(re.fullmatch(ORIGIN + '\0', configured) and re.fullmatch(ORIGIN + '\n', effective),
            'origin 必须唯一指向 GitHub 的 noel-psc/camp-gallery，地址不得带凭据')


def remote_main():
    check_origin()
    line = git('ls-remote', '--refs', '--exit-code', 'origin', MAIN, transport=True)
    revision, _, ref = line.partition('\t')
    require(re.fullmatch(SHA, revision) and revision != '0' * 40 and ref == MAIN + '\n',
            '无法确认 GitHub 上唯一的 main 提交')
    return revision


def resolve(value):
    revision = git('rev-parse', '--disambiguate=' + value.lower()).removesuffix('\n')
    require(re.fullmatch(SHA, revision) and git('cat-file', '-t', revision) == 'commit\n',
            '找不到唯一的目标提交，请核对提交号')
    return revision


def select_revision(tip, ref):
    if not git('rev-parse', '--disambiguate=' + tip):
        check_origin()
        git('fetch', '--no-tags', '--no-prune', '--no-write-fetch-head', '--no-recurse-submodules',
            '--no-auto-maintenance', '--refmap=', 'origin', tip, transport=True, timeout=120)
    require(git('cat-file', '-t', tip) == 'commit\n', '远端 main 目标不是提交')
    if ref is None:
        return tip
    revision = resolve(ref)
    require(revision == tip or revision in git('rev-list', '--first-parent', tip, '--'),
            '目标不在远端 main 主线上，请选主线提交或合并结果，不要选分支中间稿')
    return revision


def check_tools(tip):
    require(not git('diff', '--no-ext-diff', '--no-textconv', '--name-only', '-z', tip, '--', *TOOLS)
            and not git('ls-files', '--others', '-z', '--', *TOOLS),
            '本机部署工具与远端 main 不一致，请先同步部署工具')


def check_upgrade(current, revision):
    left, right = git('rev-list', '--left-right', '--count', f'{current}...{revision}', '--').split()
    if left != '0':
        raise Refused('目标早于线上版本，降级须单独回滚' if right == '0' else '目标与现网分叉，不能跨分支覆盖')
    previous, target = (git('ls-tree', sha, '--', *PROTECTED).splitlines() for sha in (current, revision))
    require(len(previous) == len(PROTECTED) and previous == target,
            '数据库、挂载或部署配置发生变化，请按迁移手册安排专项升级')


def show_updates(current):
    # Print the host receipt and HTTPS result before consulting GitHub. Never fetch on status.
    tip = remote_main()
    print('远端 main ' + tip, flush=True)
    if current == tip:
        print('线上版本与远端 main 一致')
        return
    if current == 'unknown':
        print('旧镜像未标记提交，首次接管只允许发布主线最新版本')
        return
    if git('rev-parse', '--is-shallow-repository') == 'true\n' or any(
            not git('rev-parse', '--disambiguate=' + sha) for sha in (current, tip)):
        print('本机历史不完整，暂不能判断更新范围；查询不会拉取代码')
        return
    check_upgrade(current, tip)
    span = f'{current}..{tip}'
    count = git('rev-list', '--first-parent', '--count', span, '--').strip()
    print(f'待更新：{count} 条主线提交')
    recent = git('log', '--first-parent', '-3', '--no-show-signature', '--no-decorate', '--no-notes',
                 '--format=%H %s', span, '--')
    for line in recent.rstrip('\n').split('\n'):
        title = ''.join(c for c in line[41:] if c.isprintable())
        print(f'  {line[:12]} {title[:80]}')
    check_tools(tip)


def smoke(engine, image, env):
    # Use the actual candidate, a disposable database and no host ports or business credentials.
    name = 'camp-smoke-' + secrets.token_hex(12)
    try:
        run(*engine, 'run', '-d', '--name', name, '--network=none', '--pull=never', '--read-only',
            '--cap-drop=ALL', '--security-opt=no-new-privileges', '--tmpfs', '/data:rw,mode=1777,size=64m',
            '--env', 'ADMIN_PASSWORD', image, env=dict(env, ADMIN_PASSWORD=secrets.token_urlsafe(24)), timeout=30)
        deadline = time.monotonic() + 15
        while True:
            probe = subprocess.run([*engine, 'exec', name, '/camp', 'healthcheck'], env=env, timeout=6,
                                   stdin=subprocess.DEVNULL, capture_output=True)
            if probe.returncode == 0:
                return
            require(probe.returncode == 1 and time.monotonic() < deadline, '候选镜像未通过启动检查，未推送')
            time.sleep(0.25)
    finally:
        run(*engine, 'rm', '-f', name, env=env, timeout=15)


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
        iid = tmp / 'image-id'
        run(*builder, '-f', 'Dockerfile', '--label', 'org.opencontainers.image.revision=' + revision,
            '--iidfile', str(iid), '.', cwd=src, env=env)
        image = 'sha256:' + iid.read_text().strip().removeprefix('sha256:')
        require(re.fullmatch(DIGEST, image), '缺少有效的本地镜像标识')
        smoke(engine, image, env)
    except (OSError, subprocess.SubprocessError):
        raise Refused('镜像构建或隔离启动检查失败，未推送') from None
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
    if view['phase'] in RUNNING:
        print('服务器正在处理任务，请稍后用 just status 查询，不要重复提交。')
    elif view['phase'] == 'recheck':
        print('容器已恢复健康，须按上面的目标提交号复验，不要直接更新到最新版本。')
    elif external == 'ok':
        print(f"研学营相册 · {view['current'][:12]} · 容器及公网入口正常")
    if view['retention'] == 'check':
        print('请核对备份目录和可用空间。')


def verify(host, view, url):
    if view['token'] == 'none' or view['site'] != fingerprint(url):
        show(view)
        raise Refused('现网或任务状态未确认，请先核对服务器和数据卷')
    passed = public(url)
    require(host.call('status') == view, '验收期间服务器状态变化，请运行 just status')
    show(view, 'ok' if passed else 'failed')
    require(passed, '公网 HTTPS 验收失败，保留现网。请复验同一提交')


def main(command='', *args):
    require((command == 'deploy' and len(args) <= 1) or (command == 'check' and len(args) == 1)
            or (command == 'status' and not args),
            '请使用 just deploy [提交号]、just deploy-check <提交号> 或 just status')
    ref = args[0] if args else None
    if ref is not None:
        require(re.fullmatch('[a-fA-F0-9]{7,40}', ref) and ref != '0' * 40,
                '请提供 7–40 位明确提交号，不接受分支、标签或 HEAD')
    if command == 'check':
        revision = resolve(ref)
        with tempfile.TemporaryDirectory(prefix='camp-') as tmp:
            build(Path(tmp), revision)
        print(f'隔离检查通过，提交 {revision}')
        return
    url = os.environ.get('CAMP_PUBLIC_URL', 'https://camp.noel-psc.cn').rstrip('/')
    if command == 'status':
        host = Host()
        view = host.call('status')
        if not re.fullmatch('https://[a-z0-9.-]+', url) or view['site'] != fingerprint(url):
            show(view)
            raise Refused('公网验收待确认，请核对任务状态和 CAMP_PUBLIC_URL')
        verify(host, view, url)
        require(view['phase'] != 'failed', '上次发布在切换前失败，当前仍为原版本')
        show_updates(view['current'])
        return

    require(re.fullmatch('https://[a-z0-9.-]+', url), '请配置正式 HTTPS 根地址 CAMP_PUBLIC_URL')
    tip = remote_main()
    revision = select_revision(tip, ref)
    check_tools(tip)
    host = Host()
    view = host.call('status')
    if view['phase'] == 'recheck' and view['target'] == revision and view['site'] == fingerprint(url):
        view = host.call('verify', view['job'], revision)
    if view['current'] == revision:
        verify(host, view, url)
        print('已是目标版本，无需重建或切换。')
        return
    if view['token'] == 'none':
        show(view)
        raise Refused('已有任务或状态不明，请先运行 just status 核实')
    if view['current'] == 'unknown':
        require(view['phase'] == 'legacy' and revision == tip, '旧镜像没有版本标记，首次接管只允许主线最新版本')
    else:
        check_upgrade(view['current'], revision)
    registry = os.environ.get('ACR_REGISTRY', '')
    require(re.fullmatch('[a-z0-9.-]+', registry) and view['registry'] == fingerprint(registry)
            and view['site'] == fingerprint(url), '请核对 ACR_REGISTRY 和 CAMP_PUBLIC_URL 与现网是否一致')

    def recheck():
        require(remote_main() == tip, '准备期间远端 main 已变化，未提交切换，请重新核对目标')
        check_tools(tip)
        require(host.call('status') == view, '准备期间现网或任务已变化，请先用 just status 核对')

    with tempfile.TemporaryDirectory(prefix='camp-') as directory:
        tmp = Path(directory)
        engine, image = build(tmp, revision)
        recheck()
        digest = publish(tmp, registry, revision, engine, image)
    recheck()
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
    except KeyboardInterrupt:
        sys.exit('操作中断。若已提交切换，请先用 just status 查询，不要重复发布。')
