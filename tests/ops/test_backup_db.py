"""Real GPG, temporary keys, synthetic WAL data. No live site or OSS."""
import fcntl
import hashlib
import os
from pathlib import Path
import sqlite3
import subprocess
import sys
import tempfile
import unittest


TOOL = Path(__file__).resolve().parents[2] / 'deploy/backup-db.py'


class DatabaseBackupTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory(dir='/tmp')
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        home = self.root / 'gpg'
        home.mkdir(mode=0o700)
        self.env = dict(os.environ, GNUPGHOME=str(home))
        self.addCleanup(subprocess.run, ['gpgconf', '--kill', 'gpg-agent'], env=self.env)
        gpg = ['gpg', '--batch', '--pinentry-mode', 'loopback']
        uid = 'Snapshot Test <backup@example.invalid>'
        subprocess.run(gpg + ['--passphrase', '', '--quick-gen-key', uid, 'rsa2048', 'encr', '1d'],
                       env=self.env, check=True, capture_output=True)
        self.public = self.root / 'recipient.gpg'
        subprocess.run(gpg + ['--output', self.public, '--export', uid], env=self.env, check=True)
        self.site = self.root / 'site'
        self.site.mkdir()
        (self.site / '.env').write_text('IMAGE=camp:sample\nSECRET_KEY=private-fixture-only\n')
        (self.site / 'docker-compose.yml').write_text('services: {camp: {image: camp:sample}}\n')
        self.data = self.root / 'volume'
        self.data.mkdir()
        self.db = sqlite3.connect(self.data / 'camp.sqlite3')
        self.addCleanup(self.db.close)
        self.db.executescript('''PRAGMA journal_mode=WAL;
            PRAGMA user_version=15;
            CREATE TABLE students(id INTEGER PRIMARY KEY,token TEXT);
            CREATE TABLE works(student_id REFERENCES students(id),filename TEXT);
            CREATE TABLE session_students(id INTEGER);
            CREATE TABLE group_assets(id INTEGER);
            INSERT INTO students VALUES(1,'fixture-student-qr');
            INSERT INTO works VALUES(1,'original.png');''')
        self.archive = self.root / 'snapshot.gpg'
        self.dest = self.root / 'recovered'

    def run_tool(self, *args, failure=False):
        result = subprocess.run([sys.executable, TOOL, *args], env=self.env,
                                text=True, capture_output=True, timeout=15)
        self.assertEqual(result.returncode != 0, failure, result.stderr)
        for marker in ('private-fixture-only', 'fixture-student-qr'):
            self.assertNotIn(marker, result.stdout + result.stderr)
        return result.stdout

    def backup(self, **kwargs):
        return self.run_tool('backup', '--site', self.site, '--data', self.data,
                             '--recipient', self.public, '--out', self.archive, **kwargs)

    def restore(self, checksum, **kwargs):
        return self.run_tool('restore', self.archive, '--dest', self.dest, '--sha256', checksum, **kwargs)

    def test_live_snapshot_and_isolated_restore(self):
        self.db.execute("INSERT INTO students VALUES (2,'uncommitted')")
        summary = self.backup()
        self.db.commit()
        data = self.archive.read_bytes()
        digest = hashlib.sha256(data).hexdigest()
        self.assertIn(digest, summary)
        self.assertNotIn(b'private-fixture-only', data)
        self.assertEqual(self.archive.stat().st_mode & 0o077, 0)
        self.backup(failure=True)
        self.assertEqual(self.archive.read_bytes(), data)
        self.assertIn('students=1 works_and_assets=1', self.restore(digest))
        restored = sqlite3.connect(self.dest / 'data/camp.sqlite3')
        self.addCleanup(restored.close)
        self.assertEqual(restored.execute('SELECT token,filename FROM students JOIN works ON id=student_id').fetchall(),
                         [('fixture-student-qr', 'original.png')])
        self.assertEqual(self.db.execute('SELECT count(*) FROM students').fetchone(), (2,))
        self.assertTrue((self.dest / 'data/uploads').is_dir())
        for name in ('.env', 'docker-compose.yml'):
            path = self.dest / name
            self.assertEqual(path.read_bytes(), (self.site / name).read_bytes())
            self.assertEqual(path.stat().st_mode & 0o077, 0)
        (self.dest / '.env').write_text('do not replace')
        self.restore(digest, failure=True)
        self.assertEqual((self.dest / '.env').read_text(), 'do not replace')

    def test_corruption_and_missing_private_key(self):
        self.backup()
        digest = hashlib.sha256(self.archive.read_bytes()).hexdigest()
        self.restore('0' * 64, failure=True)
        self.assertFalse(self.dest.exists())
        empty = self.root / 'empty'
        empty.mkdir(mode=0o700)
        home = self.env['GNUPGHOME']
        self.env['GNUPGHOME'] = str(empty)
        self.restore(digest, failure=True)
        self.assertFalse(self.dest.exists())
        self.env['GNUPGHOME'] = home
        damaged = self.archive.read_bytes()[:-32]
        self.archive.write_bytes(damaged)
        self.restore(hashlib.sha256(damaged).hexdigest(), failure=True)
        self.assertFalse(self.dest.exists())

    def test_update_lock_and_inconsistent_snapshot(self):
        with (self.site / '.camp-update.lock').open('a') as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            self.backup(failure=True)
            self.assertFalse(self.archive.exists())
        self.db.execute('DELETE FROM students')
        self.db.commit()
        self.backup(failure=True)
        self.assertFalse(self.archive.exists())
