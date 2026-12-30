#!/usr/bin/env python3
"""Command doubles installed only in a test's private PATH."""
import hashlib
import json
import os
from pathlib import Path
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
image = 'sha256:' + 'a' * 64
original = 'sha256:' + 'b' * 64
old = repo + '@sha256:' + '1'*64
manifest = json.dumps({'schemaVersion': 2, 'config': {'digest': image}})
new = repo + '@sha256:' + hashlib.sha256(manifest.encode()).hexdigest()
if name == 'podman' and args[0] == '--remote':
    assert args[1] == '--url' and args[2].endswith('/podman/podman.sock')
    args = args[3:]
live = (root / 'switched').exists()
cid = ('c' if live else 'd') * 64
stopped = root / 'stopped'


def flag(key):
    return (root / key).exists()


if (name == 'podman' and args[0] == 'build') or (name == 'docker' and args[:2] == ['buildx', 'build']):
    assert not any(k in os.environ for k in ('SECRET_KEY', 'ADMIN_PASSWORD', 'ACR_REGISTRY'))
    assert Path('go.mod').read_bytes() == (root / 'committed').read_bytes()
    assert Path('deploy/backup-db.py').is_file()
    assert not any(Path(p).exists() for p in ('.git', '.env', 'data', 'backups', 'extra'))
    if flag('fail-check'):
        sys.exit(1)
    if '--iidfile' in args:
        Path(args[args.index('--iidfile') + 1]).write_text(image.removeprefix('sha256:') if name == 'podman' else image)
        revision.write_text(args[args.index('--label') + 1].split('=')[1])
elif name == 'podman' and args[0] == 'push':
    assert args[-2] == image and args[-1].startswith('docker://' + repo + ':' + revision.read_text() + '-')
    (root / 'published').write_text(args[-1])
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
    import shlex
    import subprocess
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
            (root / 'switched').touch()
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
            'Id': cid, 'Image': image if live else original,
            'HostConfig': {'PortBindings': {'8000/tcp': [{'HostIp': '127.0.0.1', 'HostPort': '18081'}]}},
            'State': {'Status': 'exited' if stopped.exists() else 'running',
                      'Health': {'Status': 'unhealthy' if live and flag('fail-health') else 'healthy'}},
            'Mounts': [{'Destination': '/data', 'Type': 'volume', 'Name': 'original-data',
                        'Source': str(root / 'volume')}],
            'Config': {'Image': new if live else repo + ':old',
                       'Env': ['PUBLIC_BASE_URL=https://camp.invalid', 'ADMIN_PASSWORD=' + 'sensitive-output'],
                       'Labels': {'com.docker.compose.service': 'camp',
                                  'com.docker.compose.project.config_files': str(site / 'docker-compose.yml')}}
        }]))
    elif args[:2] == ['image', 'inspect']:
        target = args[2] in (new, image)
        labels = {'org.opencontainers.image.revision': revision.read_text()} if target and not flag('wrong-image') else {}
        print(json.dumps([{'Id': image if target else original,
            'RepoDigests': [new if target else old], 'Config': {'Labels': labels,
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
