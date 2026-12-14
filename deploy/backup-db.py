#!/usr/bin/env python3
"""Online SQLite and deployment config backup. Never starts or stops camp."""
import argparse
from contextlib import closing
import fcntl
import hashlib
import os
from pathlib import Path
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import time
import zipfile


DB = 'data/camp.sqlite3'
CONFIG = ('.env', 'docker-compose.yml')


def digest(path):
    with path.open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def check_database(db):
    if db.execute('PRAGMA integrity_check').fetchall() != [('ok',)]:
        raise ValueError('数据库完整性检查失败')
    if db.execute('PRAGMA foreign_key_check').fetchone():
        raise ValueError('存在无效外键')
    version = db.execute('PRAGMA user_version').fetchone()[0]
    if version < 15:
        raise ValueError('仅支持已升级至 v15 或更高版本的数据库')
    students, works = db.execute('''SELECT
        (SELECT count(*) FROM students) + (SELECT count(*) FROM session_students),
        (SELECT count(*) FROM works) + (SELECT count(*) FROM group_assets)''').fetchone()
    return f'schema={version} students={students} works_and_assets={works}'


def snapshot(source, target):
    deadline = time.monotonic() + 60

    def progress(status, remaining, total):
        if remaining and time.monotonic() > deadline:
            raise TimeoutError('数据库繁忙，快照超时')

    with closing(sqlite3.connect(source.resolve().as_uri() + '?mode=ro', uri=True)) as src, \
            closing(sqlite3.connect(target)) as dst:
        src.backup(dst, pages=256, progress=progress)
        # The archive is a single DB file, independent of the source WAL.
        dst.execute('PRAGMA journal_mode=DELETE')
        return check_database(dst)


def backup(args, tmp):
    site = args.site
    archive = tmp / 'snapshot.zip'
    with (site / '.camp-update.lock').open('a') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        db = tmp / 'camp.sqlite3'
        summary = snapshot(args.data / 'camp.sqlite3', db)
        with zipfile.ZipFile(archive, 'x') as bundle:
            bundle.write(db, DB)
            for name in CONFIG:
                path = site / name
                if path.is_symlink() or not path.is_file() or not path.stat().st_size:
                    raise ValueError(f'缺少有效的 {name}')
                bundle.write(path, name)
    # Only the ciphertext leaves tmpfs. Link publishes without replacing a backup.
    with tempfile.TemporaryDirectory(dir=args.out.parent) as staging:
        encrypted = Path(staging) / 'snapshot.gpg'
        subprocess.run(['gpg', '--no-options', '--homedir', str(tmp), '--batch',
                        '--recipient-file', str(args.recipient), '--output', str(encrypted),
                        '--encrypt', str(archive)], check=True)
        checksum = digest(encrypted)
        os.link(encrypted, args.out)
    print(f'{summary} sha256={checksum}')


def restore(args, tmp):
    if digest(args.archive) != args.sha256:
        raise ValueError('密文 SHA-256 不匹配')
    archive = tmp / 'snapshot.zip'
    subprocess.run(['gpg', '--no-options', '--batch', '--output', str(archive),
                    '--decrypt', str(args.archive.resolve())], check=True)
    with zipfile.ZipFile(archive) as bundle:
        if sorted(bundle.namelist()) != sorted((DB, *CONFIG)):
            raise ValueError('备份内容与预期不符')
        for name in (DB, *CONFIG):
            path = tmp / name
            path.parent.mkdir(exist_ok=True)
            with bundle.open(name) as src, path.open('xb') as dst:
                shutil.copyfileobj(src, dst)
            if not path.stat().st_size:
                raise ValueError('备份中存在空文件')
    with closing(sqlite3.connect((tmp / DB).as_uri() + '?mode=ro', uri=True)) as db:
        summary = check_database(db)
    # Create only after decryption, CRC and SQLite checks. Never merge directories.
    args.dest.mkdir(mode=0o700)
    (args.dest / 'data/uploads').mkdir(parents=True)
    for name in (*CONFIG, DB):
        with (tmp / name).open('rb') as src, (args.dest / name).open('xb') as dst:
            shutil.copyfileobj(src, dst)
    print(f'{summary} 数据库和配置已还原，启动前须恢复作品和教学资料')


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(required=True)
    save = sub.add_parser('backup')
    save.set_defaults(run=backup)
    for name in ('site', 'data', 'recipient', 'out'):
        save.add_argument('--' + name, type=Path, required=True)
    load = sub.add_parser('restore')
    load.set_defaults(run=restore)
    load.add_argument('archive', type=Path)
    load.add_argument('--sha256', required=True)
    load.add_argument('--dest', type=Path, required=True)
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(dir='/dev/shm', prefix='camp-db-') as tmp:
        args.run(args, Path(tmp))


if __name__ == '__main__':
    try:
        main()
    except (OSError, sqlite3.Error, ValueError, subprocess.CalledProcessError, zipfile.BadZipFile) as exc:
        sys.exit(f'备份或恢复失败：{exc}')
