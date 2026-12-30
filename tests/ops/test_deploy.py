"""Exercise just commands and the detached host program without a daemon or network."""
import fcntl
import hashlib
import json
import os
from pathlib import Path
import shutil
import socket
import sqlite3
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]

REGISTRY = 'registry.invalid'
REPOSITORY = REGISTRY + '/noel-dev/camp-gallery'
OLD = 'sha256:' + '1' * 64
NEW = 'sha256:' + hashlib.sha256(json.dumps({'schemaVersion': 2, 'config': {'digest': 'sha256:' + 'a'*64}}).encode()).hexdigest()


class DeployTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        def git(*args):
            return subprocess.check_output(['git', *args], cwd=ROOT).strip().decode()
        cls.revision = git('rev-parse', 'HEAD')
        cls.gitdir = git('rev-parse', '--absolute-git-dir')
        cls.committed = subprocess.check_output(['git', 'show', 'HEAD:go.mod'], cwd=ROOT)

    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.bin = self.root / 'bin'
        self.bin.mkdir()
        for name in ('podman', 'docker', 'workbench', 'curl', 'systemd-run', 'systemctl', 'skopeo'):
            tool = self.bin / name
            shutil.copyfile(ROOT / 'tests/ops/deploy_tool.py', tool)
            tool.chmod(0o755)
        self.client = self.root / 'client'
        self.client.mkdir()
        (self.client / '.git').write_text(f'gitdir: {self.gitdir}\n')
        shutil.copytree(ROOT / 'deploy', self.client / 'deploy')
        shutil.copyfile(ROOT / 'justfile', self.client / 'justfile')
        (self.root / 'committed').write_bytes(self.committed)
        for path in ('.env', 'go.mod', 'extra', 'data', 'backups'):
            (self.client / path).write_text('sensitive-output')
        self.env = dict(HOME=str(self.root), PATH=f'{self.bin}:{os.environ["PATH"]}',
                        TMPDIR=str(self.root), XDG_RUNTIME_DIR=str(self.root),
                        ADMIN_PASSWORD='sensitive-output', SECRET_KEY='sensitive-output')
        aliases = self.root / '.config/shell/aliases'
        aliases.parent.mkdir(parents=True)
        aliases.write_text("alias sshali='workbench connect --instance-id i-test --region cn-test -u operator'\n")
        self.env.update(ACR_REGISTRY=REGISTRY, CAMP_PUBLIC_URL='https://camp.invalid')
        self.site = self.root / 'site'
        self.site.mkdir()
        self.config = self.site / '.env'
        self.settings = 'ADMIN_PASSWORD=' + 'sensitive-output\n' + 'SECRET_KEY=' + 'keep-key\n'
        self.config.write_text('IMAGE=old\n' + self.settings)
        (self.site / 'docker-compose.yml').write_text('services:\n  camp:\n    image: ${IMAGE}\n')
        self.data = self.root / 'volume'
        self.data.mkdir()
        with sqlite3.connect(self.data / 'camp.sqlite3') as db:
            db.execute('PRAGMA user_version=17')
        (self.data / 'uploads').mkdir()
        (self.data / 'uploads/photo').write_bytes(b'original-photo')

    def command(self, *args, **env):
        result = subprocess.run(['just', *args], cwd=self.client, env={**self.env, **env},
                                capture_output=True, text=True, timeout=15)
        for private in ('sensitive-output', 'keep-key', 'i-test', 'camp.invalid', REGISTRY):
            self.assertNotIn(private, result.stdout + result.stderr)
        return result

    def calls(self):
        path = self.root / 'calls'
        return [json.loads(line) for line in path.read_text().splitlines()] if path.exists() else []

    def test_check_uses_only_committed_sources_and_no_business_credentials(self):
        result = self.command('deploy-check', self.revision[:7])
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(self.revision, result.stdout)
        self.assertTrue(self.calls())
        self.assertTrue(all(c[:2] == ['podman', 'build'] for c in self.calls()))

    def test_adopt_legacy_digest_then_reverify_without_restarting(self):
        status = self.command('status')
        self.assertEqual(status.returncode, 0, status.stderr)
        self.assertIn('current=unknown', status.stdout)
        self.assertIn(OLD, status.stdout)
        self.assertEqual(set(p.name for p in self.site.iterdir()), {'.env', 'docker-compose.yml'})
        result = self.command('deploy', self.revision[:9])
        self.assertEqual(result.returncode, 0, result.stderr + result.stdout)
        self.assertIn('current=' + self.revision, result.stdout)
        self.assertIn('https=ok', result.stdout)
        self.assertIn('business=manual', result.stdout)
        self.assertIn(REPOSITORY + '@' + NEW, self.config.read_text())
        self.assertIn(self.settings, self.config.read_text())
        backup, = (self.site / 'backups').glob('update-*')
        self.assertEqual((backup / 'data/uploads/photo').read_bytes(), b'original-photo')
        self.assertEqual(backup.stat().st_mode & 0o777, 0o700)
        repeated = self.command('deploy', self.revision)
        self.assertEqual(repeated.returncode, 0, repeated.stderr)
        self.assertIn('https=ok', repeated.stdout)
        ops = self.calls()
        pushes = [c for c in ops if c[:2] == ['podman', 'push']]
        self.assertEqual(len(pushes), 1)
        self.assertIn(self.revision, pushes[0][-1])
        self.assertEqual([c[2] for c in ops if c[1] == 'pull'], [REPOSITORY + '@' + NEW])
        self.assertEqual(len([c for c in ops if 'stop' in c]), 1)
        self.assertEqual(len([c for c in ops if 'up' in c]), 1)
        self.assertFalse(any('caddy' in c or 'down' in c or 'prune' in c for c in ops))

    def test_rootless_socket_and_missing_push_receipt_are_checked_against_the_registry(self):
        (self.root / 'empty-receipt').touch()
        runtime = self.root / 'run'
        (runtime / 'podman').mkdir(parents=True)
        with socket.socket(socket.AF_UNIX) as sock:
            sock.bind(str(runtime / 'podman/podman.sock'))
            result = self.command('deploy', self.revision, XDG_RUNTIME_DIR=str(runtime))
        self.assertEqual(result.returncode, 0, result.stderr)
        calls = self.calls()
        self.assertEqual(len([c for c in calls if c[:2] == ['podman', '--remote'] and 'push' in c]), 1)
        self.assertTrue(any(c[0] == 'skopeo' for c in calls))
        self.assertIn(REPOSITORY + '@' + NEW, self.config.read_text())

    def test_registry_returning_another_config_does_not_start_the_host(self):
        (self.root / 'bad-manifest').touch()
        result = self.command('deploy', self.revision)
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse(any('stop' in c or c[0] == 'systemd-run' for c in self.calls()))

    def test_status_can_find_host_receipt_without_public_probe_config(self):
        status = self.command('status', CAMP_PUBLIC_URL='')
        self.assertIn(OLD, status.stdout)
        self.assertIn('https=pending', status.stdout)
        self.assertFalse(any(c[0] == 'curl' for c in self.calls()))

    def test_docker_only_client_uses_registry_digest(self):
        (self.bin / 'podman').unlink()
        for name in ('sh', 'git', 'python3', 'just'):
            (self.bin / name).symlink_to(shutil.which(name))
        result = self.command('deploy', self.revision, PATH=str(self.bin))
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(REPOSITORY + '@' + NEW, self.config.read_text())
        self.assertEqual(len([c for c in self.calls() if c[:2] == ['docker', 'push']]), 1)

    def test_failed_gate_cannot_publish(self):
        (self.root / 'fail-check').touch()
        self.assertNotEqual(self.command('deploy', self.revision).returncode, 0)
        self.assertFalse(any(c[1] in ('pull', 'push') or 'stop' in c for c in self.calls()))

    def test_duplicate_receipt_blocks_publication(self):
        (self.root / 'duplicate').touch()
        self.assertNotEqual(self.command('deploy', self.revision).returncode, 0)
        self.assertFalse(any(c[0] in ('podman', 'systemd-run') for c in self.calls()))

    def test_stale_or_unlabeled_target_is_rejected_before_stop(self):
        (self.root / 'wrong-image').touch()
        before = self.config.read_bytes()
        self.assertNotEqual(self.command('deploy', self.revision).returncode, 0)
        self.assertEqual(before, self.config.read_bytes())
        self.assertFalse(any('stop' in c for c in self.calls()))

    def test_changed_proxy_port_cannot_interrupt_existing_site(self):
        (self.root / 'wrong-port').touch()
        self.assertNotEqual(self.command('deploy', self.revision).returncode, 0)
        self.assertFalse(any('stop' in c for c in self.calls()))

    def test_shared_lock_excludes_another_release(self):
        with (self.site / '.camp-update.lock').open('a') as lock:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            self.assertNotEqual(self.command('deploy', self.revision).returncode, 0)
        self.assertFalse(any(c[0] == 'systemd-run' or c[1] == 'pull' for c in self.calls()))

    def test_disconnected_submit_is_queryable_from_another_controller(self):
        (self.root / 'defer').touch()
        (self.root / 'disconnect').touch()
        interrupted = self.command('deploy', self.revision)
        self.assertNotEqual(interrupted.returncode, 0)
        ident = interrupted.stdout.split()[0]
        other = self.root / 'other'
        shutil.copytree(self.root / '.config', other / '.config')
        status = self.command('status', HOME=str(other))
        self.assertIn(ident, status.stdout)
        self.assertIn('phase=queued', status.stdout)
        # Another controller may already have built against the same preflight.
        sent, = [c for c in self.calls() if c[0] == 'workbench' and ' submit ' in c[-1]]
        conflict = sent.copy()
        prefix, _, suffix = sent[-1].partition(' submit ')
        token, _, _, digest, image = suffix.split()
        conflict[-1] = prefix + ' submit ' + ' '.join((token, '9'*32, 'f'*40, digest, image))
        blocked = subprocess.run(conflict, env=self.env, capture_output=True, timeout=5)
        self.assertNotEqual(blocked.returncode, 0)
        self.assertNotEqual(self.command('deploy', self.revision, HOME=str(other)).returncode, 0)
        unit = self.root / 'unit'
        subprocess.run(json.loads(unit.read_text()), cwd=self.site, env=self.env,
                       check=True, capture_output=True, timeout=10)
        unit.unlink()
        status = self.command('status', HOME=str(other))
        self.assertEqual(status.returncode, 0, status.stderr)
        self.assertIn(ident, status.stdout)
        self.assertIn('phase=healthy', status.stdout)
        self.assertEqual(len([c for c in self.calls() if 'stop' in c]), 1)
        self.assertEqual(len([c for c in self.calls() if c[0] == 'systemd-run']), 1)
        state = self.site / '.camp-release'
        self.assertEqual(state.stat().st_mode & 0o777, 0o700)
        self.assertTrue(all(p.stat().st_mode & 0o777 == 0o600 for p in state.iterdir()))

    def test_pull_failure_never_touches_live_configuration(self):
        before = self.config.read_bytes()
        (self.root / 'fail-pull').touch()
        result = self.command('deploy', self.revision)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('phase=failed', result.stdout)
        self.assertEqual(before, self.config.read_bytes())
        self.assertFalse(any('stop' in c for c in self.calls()))

    def test_vanished_unit_cannot_be_replaced_by_another_release(self):
        (self.root / 'defer').touch()
        (self.root / 'disconnect').touch()
        self.assertNotEqual(self.command('deploy', self.revision).returncode, 0)
        (self.root / 'unit').unlink()
        result = self.command('deploy', self.revision)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('phase=interrupted', result.stdout)
        self.assertEqual(len([c for c in self.calls() if c[0] == 'systemd-run']), 1)

    def test_unconfirmed_stop_never_copies_data_or_restarts_an_active_container(self):
        (self.root / 'stop-unconfirmed').touch()
        before = self.config.read_bytes()
        self.assertNotEqual(self.command('deploy', self.revision).returncode, 0)
        self.assertFalse(any(c[1] in ('cp', 'start') or 'up' in c for c in self.calls()))
        self.assertEqual(self.config.read_bytes(), before)

    def test_backup_failure_starts_the_original_container_without_recreation(self):
        (self.root / 'fail-backup').touch()
        before = self.config.read_bytes()
        result = self.command('deploy', self.revision)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('phase=failed', result.stdout)
        self.assertIn(['docker', 'start', 'd'*64], self.calls())
        self.assertEqual(before, self.config.read_bytes())
        self.assertFalse((self.root / 'stopped').exists())
        self.assertFalse(any('up' in c for c in self.calls()))

    def test_new_writes_survive_failed_health_and_same_target_recheck(self):
        failing = self.root / 'fail-health'
        failing.touch()
        result = self.command('deploy', self.revision)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('phase=manual', result.stdout)
        self.assertNotEqual(self.command('deploy', self.revision).returncode, 0)
        self.assertIn(NEW, self.config.read_text())
        self.assertEqual((self.data / 'uploads/new').read_bytes(), b'new-write')
        failing.unlink()
        repeated = self.command('deploy', self.revision)
        self.assertEqual(repeated.returncode, 0, repeated.stderr + repeated.stdout)
        self.assertIn('phase=healthy', repeated.stdout)
        self.assertEqual(len([c for c in self.calls() if 'stop' in c]), 1)
        self.assertEqual(len([c for c in self.calls() if 'up' in c]), 1)
        self.assertFalse(any('volume' in c or 'create' in c for c in self.calls()))

    def test_https_failure_does_not_repeat_server_switch(self):
        failing = self.root / 'fail-https'
        failing.touch()
        result = self.command('deploy', self.revision)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('phase=healthy', result.stdout)
        self.assertIn('https=failed', result.stdout)
        failing.unlink()
        self.assertEqual(self.command('deploy', self.revision).returncode, 0)
        self.assertEqual(len([c for c in self.calls() if c[0] == 'systemd-run']), 1)

    def test_missing_container_preserves_receipt_and_blocks_redeploy(self):
        (self.root / 'lost-container').touch()
        result = self.command('deploy', self.revision)
        self.assertNotEqual(result.returncode, 0)
        status = self.command('status')
        self.assertNotEqual(status.returncode, 0)
        self.assertIn('target=' + self.revision, status.stdout)
        self.assertIn('health=unknown', status.stdout)
        self.assertNotEqual(self.command('deploy', self.revision).returncode, 0)
        self.assertEqual(len([c for c in self.calls() if 'up' in c]), 1)

    def test_successful_migration_preserves_its_pre_upgrade_backup(self):
        (self.root / 'upgrade').touch()
        result = self.command('deploy', self.revision)
        self.assertEqual(result.returncode, 0, result.stderr)
        ident = result.stdout.split()[0].removeprefix('job=')
        backup, = (self.site / 'backups').glob('update-*')
        self.assertIn(ident, backup.name)
        self.assertFalse((backup / '.ordinary-release').exists())
        with sqlite3.connect(backup / 'data/camp.sqlite3') as db:
            self.assertEqual(db.execute('PRAGMA user_version').fetchone()[0], 17)

    def test_rotation_only_removes_old_ordinary_successful_backups(self):
        backups = self.site / 'backups'
        old = [backups / f'update-20250101T00000{i}Z-42' for i in range(5)]
        for i, folder in enumerate(old):
            (folder / 'data').mkdir(parents=True)
            (folder / 'data/camp.sqlite3').touch()
            if i:
                (folder / '.ordinary-release').touch()
            os.utime(folder, (i, i))
        (old[1] / '.keep').touch()
        link = backups / 'update-20240101T000000Z-12'
        link.symlink_to(old[2])
        result = self.command('deploy', self.revision)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertFalse(old[2].exists())
        self.assertTrue(link.is_symlink())
        self.assertTrue(all(p.exists() for p in (*old[:2], *old[3:])))

    def test_non_commit_inputs_cannot_run_commands(self):
        for value in ('HEAD', 'main', 'abc123', '0'*41, '--help', '$(touch injected)', "';touch injected;#"):
            self.assertNotEqual(self.command('deploy-check', value).returncode, 0, value)
            self.assertNotEqual(self.command('deploy', value).returncode, 0, value)
        self.assertFalse((self.client / 'injected').exists())
        self.assertEqual(self.calls(), [])


if __name__ == '__main__':
    unittest.main()
