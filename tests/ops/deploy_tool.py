#!/usr/bin/env python3
"""Command doubles installed only in a test's private PATH."""
import hashlib
import json
import os
from pathlib import Path
import shlex
import subprocess
import sys

root = Path(sys.argv[0]).resolve().parent.parent
args = sys.argv[1:]
name = Path(sys.argv[0]).name
with (root / 'calls').open('a') as log:
    log.write(json.dumps([name, *args]) + '\n')
print('sensitive-output', file=sys.stderr)
site = root / 'site'
unit = root / 'unit'
revision = root / 'revision'
repo = 'registry.invalid/noel-dev/camp-gallery'
original = 'sha256:' + 'b' * 64
old = repo + '@sha256:' + '1'*64
remote = root / 'remote.git'
smoke = root / 'smoke'
if name == 'podman' and args[0] == '--remote':
    assert args[1] == '--url' and args[2].endswith('/podman/podman.sock')
    args = args[3:]
switched = root / 'switched'
live = switched.exists()
live_image, live_ref, live_rev = json.loads(switched.read_text()) if live else (original, old, '')
cid = hashlib.sha256(('container-' + live_rev).encode()).hexdigest() if live else 'd' * 64
stopped = root / 'stopped'


def flag(key):
    return (root / key).exists()


def advance(stage):
    marker = root / ('advance-' + stage)
    if marker.exists():
        subprocess.run(['git', '--git-dir', remote, 'update-ref', 'refs/heads/main', marker.read_text()], check=True)


if name == 'ssh':
    assert args[-2] == 'git@github.com'
    assert shlex.split(args[-1]) == ['git-upload-pack', 'noel-psc/camp-gallery.git']
    if flag('fail-ssh'):
        sys.exit(1)
    os.execvp('git', ['git', 'upload-pack', str(remote)])

building = (name == 'podman' and args[0] == 'build') or (name == 'docker' and args[:2] == ['buildx', 'build'])
if building:
    assert not any(k in os.environ for k in ('SECRET_KEY', 'ADMIN_PASSWORD', 'ACR_REGISTRY'))
    assert {p.name for p in Path('.').iterdir()} == {
        'Dockerfile', '.dockerignore', 'go.mod', 'go.sum', 'package.json', 'pnpm-lock.yaml',
        'pnpm-workspace.yaml', 'tsconfig.json', 'frontend', 'web', 'cmd', 'internal'}
    key, value = args[args.index('--label') + 1].split('=')
    assert key == 'org.opencontainers.image.revision'
    assert Path('go.mod').read_bytes() == subprocess.check_output(['git', '--git-dir', remote, 'show', value + ':go.mod'])
    revision.write_text(value)

if revision.exists():
    image = 'sha256:' + hashlib.sha256(revision.read_bytes()).hexdigest()
    manifest = json.dumps({'schemaVersion': 2, 'config': {'digest': image}})
    new = repo + '@sha256:' + hashlib.sha256(manifest.encode()).hexdigest()

if building:
    Path(args[args.index('--iidfile') + 1]).write_text(image.removeprefix('sha256:') if name == 'podman' else image)
    advance('build')
elif name in ('podman', 'docker') and args[0] == 'run':
    container = args[args.index('--name') + 1]
    assert container.startswith('camp-smoke-') and container != 'camp-smoke-'
    assert {'-d', '--network=none', '--pull=never', '--read-only'} <= set(args) and args[-1] == image
    assert ('--env', 'ADMIN_PASSWORD') in zip(args, args[1:])
    password = os.environ['ADMIN_PASSWORD']
    assert password and password != 'sensitive-output' and not any(password in arg for arg in args)
    assert 'SECRET_KEY' not in os.environ and 'ACR_REGISTRY' not in os.environ
    if flag('fail-check'):
        sys.exit(1)
    smoke.write_text(container)
    print('e' * 64)
elif name in ('podman', 'docker') and args[0] == 'exec':
    assert args[1:] == [smoke.read_text(), '/camp', 'healthcheck']
elif name in ('podman', 'docker') and args[0] == 'rm':
    assert args[1] == '-f'
    if smoke.exists():
        assert args[2:] == [smoke.read_text()]
        smoke.unlink()
elif name == 'podman' and args[0] == 'push':
    assert args[-2] == image and args[-1].startswith('docker://' + repo + ':' + revision.read_text() + '-')
    (root / 'published').write_text(args[-1])
    advance('push')
    Path(args[args.index('--digestfile') + 1]).write_text('' if flag('empty-receipt') else new.split('@')[1])
elif name == 'skopeo':
    assert args[-1] == (root / 'published').read_text()
    sys.stdout.write(manifest.replace(image, original) if flag('bad-manifest') else manifest)
elif name == 'docker' and args[0] == 'tag':
    assert args[1] == image and args[2].startswith(repo + ':' + revision.read_text() + '-')
    (root / 'tag').write_text(args[2])
elif name == 'docker' and args[0] == 'push':
    assert args[1] == (root / 'tag').read_text()
    print(f"{revision.read_text()}: digest: {new.split('@')[1]} size: 1024")
elif name == 'workbench':
    assert args[0] == 'exec' and args[args.index('-u') + 1] == 'operator'
    assert len(args[args.index('-c') + 1].encode()) <= 8000
    script = shlex.split(args[args.index('-c') + 1])
    assert script[:7] == ['cd', '/opt/camp-gallery', '&&', 'sudo', '-n', '/usr/bin/python3', '-IB']
    result = subprocess.run([sys.executable, *script[6:]], cwd=site, capture_output=True)
    if unit.exists() and not flag('defer'):
        subprocess.run(json.loads(unit.read_text()), cwd=site, capture_output=True)
        unit.unlink()
    print('sensitive-output')
    if flag('disconnect') and 'submit' in script:
        sys.exit(1)
    print(result.stdout.decode())
    if flag('duplicate'):
        print(result.stdout.decode())
    sys.exit(result.returncode)
elif name == 'systemd-run':
    assert not unit.exists() and '--wait' not in args
    unit.write_text(json.dumps([sys.executable, *args[args.index('/usr/bin/python3') + 1:]]))
elif name == 'systemctl':
    sys.exit(0 if unit.exists() else 3)
elif name == 'curl':
    assert args[-1] == 'https://camp.invalid/healthz'
    print('{"status":"ok","version":"v1"}')
    print('503' if flag('fail-https') else '200')
elif name == 'docker':
    assert Path.cwd() == site
    if args[:3] == ['compose', '--env-file', '.env']:
        op = args[3:]
        if op[0] == 'ps':
            print('' if live and flag('lost-container') else cid)
        elif op[0] == 'config':
            print(json.dumps({'services': {'camp': {
                'image': os.environ.get('IMAGE', 'old'),
                'environment': {'PUBLIC_BASE_URL': 'https://camp.invalid'},
                'ports': [{'host_ip': '127.0.0.1', 'target': 8000, 'published': '18080' if flag('wrong-port') else '18081'}],
                'volumes': [{'type': 'volume', 'source': 'camp-data', 'target': '/data'}]}},
                'volumes': {'camp-data': {'name': 'original-data'}}}))
        elif op == ['stop', 'camp']:
            if not flag('stop-unconfirmed'):
                stopped.touch()
        elif op[0] == 'up' and op[-1] == 'camp':
            assert '--no-deps' in op and op[op.index('--pull') + 1] == 'never'
            assert new in (site / '.env').read_text()
            stopped.unlink()
            switched.write_text(json.dumps([image, new, revision.read_text()]))
            (root / 'volume/uploads/new').write_bytes(b'new-write')
            if flag('upgrade'):
                import sqlite3
                with sqlite3.connect(root / 'volume/camp.sqlite3') as db:
                    db.execute('PRAGMA user_version=18')
        else:
            sys.exit(2)
    elif args[0] == 'inspect':
        assert args[1] == cid
        print(json.dumps([{
            'Id': cid, 'Image': live_image,
            'HostConfig': {'PortBindings': {'8000/tcp': [{'HostIp': '127.0.0.1', 'HostPort': '18081'}]}},
            'State': {'Status': 'exited' if stopped.exists() else 'running',
                      'Health': {'Status': 'unhealthy' if live and flag('fail-health') else 'healthy'}},
            'Mounts': [{'Destination': '/data', 'Type': 'volume', 'Name': 'original-data',
                        'Source': str(root / 'volume')}],
            'Config': {'Image': live_ref if live else repo + ':old',
                       'Env': ['PUBLIC_BASE_URL=https://camp.invalid', 'ADMIN_PASSWORD=' + 'sensitive-output'],
                       'Labels': {'com.docker.compose.service': 'camp',
                                  'com.docker.compose.project.config_files': str(site / 'docker-compose.yml')}}
        }]))
    elif args[:2] == ['image', 'inspect']:
        if args[2] == live_image:
            inspected, ref, label = live_image, live_ref, live_rev
        else:
            assert args[2] == new
            inspected, ref, label = image, new, revision.read_text()
        labels = {'org.opencontainers.image.revision': label} if label and not flag('wrong-image') else {}
        print(json.dumps([{'Id': inspected,
            'RepoDigests': [ref], 'Config': {'Labels': labels,
            'Healthcheck': {'Test': ['CMD', '/camp', 'healthcheck']}}}]))
    elif args[0] == 'pull':
        sys.exit(1 if flag('fail-pull') or args[1] != new else 0)
    elif args[:2] == ['cp', '-a']:
        assert args[2] == cid + ':/data/.' and stopped.exists()
        if flag('fail-backup'):
            sys.exit(1)
        import shutil
        shutil.copytree(root / 'volume', args[3])
    elif args == ['start', cid]:
        stopped.unlink()
    else:
        sys.exit(2)
else:
    sys.exit(2)
