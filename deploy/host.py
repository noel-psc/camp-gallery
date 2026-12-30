"""Sent over Workbench. Only the systemd service may stop or replace camp."""
from contextlib import closing
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import time

STATE = Path('.camp-release')
ACTIVE = STATE / 'active.json'
LOCK = Path('.camp-update.lock')  # shared with both existing backup commands
SHA = r'[0-9a-f]{40}'
DIGEST = r'sha256:[0-9a-f]{64}'
RUNNING = ('queued', 'pulling', 'backup', 'switching')
ERRORS = (OSError, ValueError, KeyError, TypeError, sqlite3.Error, subprocess.SubprocessError)


def check(condition):
    if not condition:
        raise ValueError('unverified host state')


def fingerprint(value):
    return hashlib.sha256(value.encode()).hexdigest()


def atomic(path, data):
    fd, name = tempfile.mkstemp(dir=path.parent)
    try:
        with os.fdopen(fd, 'wb') as stream:
            stream.write(data)
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(name, path)
        directory = os.open(path.parent, os.O_DIRECTORY)
        try:
            os.fsync(directory)
        finally:
            os.close(directory)
    finally:
        Path(name).unlink(missing_ok=True)


def record(job, phase):
    job['phase'] = phase
    atomic(ACTIVE, json.dumps(job).encode())


def latest():
    if not STATE.exists():
        return None
    check(not STATE.is_symlink() and STATE.stat().st_uid == os.geteuid() and not STATE.stat().st_mode & 0o077)
    if not ACTIVE.exists():
        check(not any(STATE.iterdir()))
        return None
    job = json.loads(ACTIVE.read_bytes())
    check(re.fullmatch('[0-9a-f]{32}', job['job']) and re.fullmatch(SHA, job['target'])
          and re.fullmatch(DIGEST, job['digest']) and re.fullmatch(DIGEST, job['image']))
    return job


def command(*args, **options):
    return subprocess.run(args, check=True, stdin=subprocess.DEVNULL, capture_output=True,
                          **options).stdout


def compose(*args, **options):
    return command('docker', 'compose', '--env-file', '.env', *args, **options)


def inspect_image(image, expected=None):
    meta, = json.loads(command('docker', 'image', 'inspect', image))
    config = meta['Config']
    revision = (config.get('Labels') or {}).get('org.opencontainers.image.revision', 'unknown')
    if expected:
        check(meta['Id'] == expected['image'] and revision == expected['target']
              and image in meta['RepoDigests'] and config['Healthcheck']['Test'] == ['CMD', '/camp', 'healthcheck'])
    else:
        check(meta['Id'] == image and (revision == 'unknown' or re.fullmatch(SHA, revision)))
    return meta['RepoDigests'], revision


def live():
    cid = compose('ps', '-aq', 'camp').decode().strip()
    check(re.fullmatch('[0-9a-f]{12,64}', cid))
    info, = json.loads(command('docker', 'inspect', cid))
    config = info['Config']
    check(info['Id'].startswith(cid) and config['Labels']['com.docker.compose.service'] == 'camp')
    volume, = [m for m in info['Mounts'] if m['Destination'] == '/data']
    check(volume['Type'] == 'volume' and volume['Name'])
    binding, = info['HostConfig']['PortBindings']['8000/tcp']
    check(binding['HostIp'] == '127.0.0.1' and binding['HostPort'].isdigit())
    digests, revision = inspect_image(info['Image'])
    refs = [ref for ref in digests if re.fullmatch(r'[a-z0-9.-]+/noel-dev/camp-gallery@' + DIGEST, ref)]
    if revision != 'unknown':
        refs = [ref for ref in refs if ref == config['Image']]
    ref, = refs
    repo, digest = ref.split('@')
    site, = [s.partition('=')[2].rstrip('/') for s in config['Env'] if s.startswith('PUBLIC_BASE_URL=')]
    health = info['State']['Health']['Status'] if info['State']['Status'] == 'running' else 'stopped'
    identity = dict(cid=info['Id'], volume=volume['Name'], port=binding['HostPort'], image=info['Image'], digest=digest,
                    revision=revision, registry=fingerprint(repo.split('/')[0]), site=fingerprint(site))
    return identity, health, repo, info, Path(volume['Source'])


def matches(job, identity):
    return (identity['digest'] == job['digest'] and identity['image'] == job['image']
            and identity['revision'] == job['target'] and all(
                identity[k] == job['prior'][k] for k in ('volume', 'port', 'site', 'registry')))


def report(job):
    view = dict(job='none', phase='legacy', current='unknown', current_digest='unknown', retention='normal',
                target='unknown', digest='unknown', health='unknown', token='none', site='none', registry='none')
    if job:
        view.update({k: job[k] for k in ('job', 'phase', 'target', 'digest')})
        view['retention'] = job.get('retention', 'normal')
        if job['phase'] in RUNNING:
            unit = 'camp-release-' + job['job'] + '.service'
            if subprocess.run(['systemctl', 'is-active', '--quiet', unit], capture_output=True).returncode == 0:
                return view
            view['phase'] = 'interrupted'
    try:
        identity, health, *_ = live()
    except ERRORS:
        # A vanished container must not conceal the last durable job or permit another switch.
        if view['phase'] not in ('manual', 'interrupted'):
            view['phase'] = 'drift'
        return view
    view.update(current=identity['revision'], current_digest=identity['digest'], health=health,
                site=identity['site'], registry=identity['registry'])
    phase = view['phase']
    if ((phase == 'legacy' and identity['revision'] == 'unknown')
            or (phase == 'healthy' and matches(job, identity))
            or (phase == 'failed' and identity == job['prior'])):
        if health == 'healthy':
            view['token'] = fingerprint(json.dumps([job, identity], sort_keys=True))
    elif phase in ('manual', 'interrupted') and health == 'healthy' and matches(job, identity):
        view['phase'] = 'recheck'
    elif phase not in ('manual', 'interrupted'):
        view['phase'] = 'drift'
    return view


def control(source, nonce, action, *args):
    os.umask(0o077)
    for key in ('IMAGE', 'COMPOSE_FILE', 'COMPOSE_PROJECT_NAME', 'COMPOSE_PROFILES'):
        os.environ.pop(key, None)
    if action == 'status':
        view = report(latest())
    else:
        with LOCK.open('a') as lock:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            job = latest()
            view = report(job)
            if action == 'verify':
                check(view['phase'] == 'recheck' and args == (job['job'], job['target']))
                record(job, 'healthy')
                view = report(job)
            else:
                check(action == 'submit')
                token, ident, target, digest, image = args
                check(token != 'none' and token == view['token'] and target != view['current']
                      and re.fullmatch('[0-9a-f]{32}', ident) and re.fullmatch(SHA, target)
                      and re.fullmatch(DIGEST, digest) and re.fullmatch(DIGEST, image))
                prior, health, *_ = live()
                check(health == 'healthy' and token == fingerprint(json.dumps([job, prior], sort_keys=True)))
                STATE.mkdir(mode=0o700, exist_ok=True)
                if job:
                    atomic(STATE / (job['job'] + '.json'), ACTIVE.read_bytes())
                worker = STATE / 'worker.py'
                atomic(worker, source + b'\nwork(sys.argv[1])\n')
                job = dict(job=ident, target=target, digest=digest, image=image, prior=prior)
                record(job, 'queued')
                command('systemd-run', '--quiet', '--collect', '--service-type=exec',
                        '--unit=camp-release-' + ident, '--working-directory=' + str(Path.cwd()),
                        '--property=UMask=0077', '--property=StandardOutput=null', '--property=StandardError=null',
                        '/usr/bin/python3', '-IB', str(worker.resolve()), ident)
                view = report(job)
    print('CAMP-' + nonce + ' ' + json.dumps(view))


def check_plan(target, prior):
    plan = json.loads(compose('config', '--format', 'json', env={**os.environ, 'IMAGE': target}))
    service = plan['services']['camp']
    mount, = [m for m in service['volumes'] if m['target'] == '/data']
    check(service['image'] == target and mount['type'] == 'volume'
          and fingerprint(service['environment']['PUBLIC_BASE_URL'].rstrip('/')) == prior['site']
          and plan['volumes'][mount['source']]['name'] == prior['volume'])
    port, = service['ports']
    check(port['host_ip'] == '127.0.0.1' and port['target'] == 8000 and str(port['published']) == prior['port'])


def version(folder, validate=False):
    path = folder / 'camp.sqlite3'
    check(not path.is_symlink() and path.stat().st_size > 0)
    with closing(sqlite3.connect(path.resolve().as_uri() + '?mode=ro', uri=True)) as db:
        if validate:
            check(db.execute('PRAGMA quick_check').fetchall() == [('ok',)])
        return db.execute('PRAGMA user_version').fetchone()[0]


def rotate(backup, before, source):
    if not before or before != version(source):
        return
    marker = '.ordinary-release'
    (backup / marker).touch(exist_ok=False)
    previous = []
    for folder in backup.parent.iterdir():
        if folder == backup or folder.is_symlink() or not re.fullmatch(
                r'update-[0-9]{8}T[0-9]{6}Z-(?:[0-9]+|[0-9a-f]{32})', folder.name):
            continue
        flag = folder / marker
        if (flag.is_file() and not flag.is_symlink() and not (folder / '.keep').exists()
                and (folder / 'data/camp.sqlite3').is_file()):
            previous.append(folder)
    for folder in sorted(previous, key=lambda p: p.stat().st_mtime_ns, reverse=True)[2:]:
        shutil.rmtree(folder)


def wait_healthy(job):
    deadline = time.monotonic() + 120
    while True:
        identity, health, *_, source = live()
        check(matches(job, identity))
        if health == 'healthy':
            return source
        check(health == 'starting' and time.monotonic() < deadline)
        time.sleep(2)


def deploy(job):
    prior, health, repo, info, _ = live()
    check(prior == job['prior'] and health == 'healthy')
    record(job, 'pulling')
    target = repo + '@' + job['digest']
    command('docker', 'pull', target)
    inspect_image(target, job)
    check_plan(target, prior)
    env = Path('.env')
    check(not env.is_symlink() and not Path('backups').is_symlink())
    backup = Path('backups') / ('update-' + time.strftime('%Y%m%dT%H%M%SZ-', time.gmtime()) + job['job'])
    backup.mkdir(mode=0o700, parents=True)
    backup.parent.chmod(0o700)
    original = env.read_bytes()
    (backup / 'env-before').write_bytes(original)
    (backup / 'container-before.json').write_text(json.dumps(info))
    (backup / 'old-image-id.txt').write_text(prior['image'])
    files = info['Config']['Labels']['com.docker.compose.project.config_files'].split(',')
    for path in map(Path, files):
        check(path.parent == Path.cwd() and not path.is_symlink())
        shutil.copyfile(path, backup / path.name)
    check(live()[0] == prior)
    record(job, 'backup')
    try:
        compose('stop', 'camp')
        stopped, health, *_ = live()
        check(stopped == prior and health == 'stopped')
        command('docker', 'cp', '-a', prior['cid'] + ':/data/.', str(backup / 'data'))
        before = version(backup / 'data', validate=True)
        line = b"IMAGE='" + target.encode() + b"'"
        updated, count = re.subn(rb'(?m)^[ \t]*(?:export[ \t]+)?IMAGE[ \t]*=.*$', line, original)
        check(count <= 1 and env.read_bytes() == original)
        record(job, 'switching')
        atomic(env, updated if count else original + b'\n' + line + b'\n')
    except ERRORS:
        # No replacement has been attempted. The original container still owns the volume.
        actual, health, *_ = live()
        if actual == prior and health == 'stopped' and env.read_bytes() == original:
            command('docker', 'start', prior['cid'])
        raise
    # From here on even a failed `up` can mean the new app has accepted writes.
    compose('up', '-d', '--no-build', '--no-deps', '--force-recreate', '--pull', 'never', 'camp',
            env={**os.environ, 'IMAGE': target})
    source = wait_healthy(job)
    try:
        rotate(backup, before, source)
    except (OSError, sqlite3.Error, ValueError):
        job['retention'] = 'check'
    record(job, 'healthy')


def work(ident):
    os.umask(0o077)
    with LOCK.open('a') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        job = latest()
        check(job['job'] == ident and job['phase'] == 'queued')
        try:
            deploy(job)
        except ERRORS:
            record(job, 'manual' if job['phase'] in ('switching', 'healthy') else 'failed')
            raise
