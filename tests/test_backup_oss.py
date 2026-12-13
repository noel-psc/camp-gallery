"""Test OSS backup script with local fake Docker/ossutil; never contacts a bucket."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
FAKE_DOCKER = r'''#!/usr/bin/env python3
import json, os, shutil, sys
from pathlib import Path
root=Path(os.environ['FAKE_ROOT']); calls=root/'docker.jsonl'
args=sys.argv[1:]; calls.open('a').write(json.dumps(args)+'\n')
if args[:3] == ['compose','--env-file','.env']:
    op=args[3:]
    if op[:2] == ['ps','-q']: print('camp-container')
    elif op[0] in ('stop','start'): pass
elif args[:2] == ['cp','-a']:
    src,dst=args[2:]
    if src == 'camp-container:/data/.':
        d=Path(dst); d.mkdir(parents=True,exist_ok=True)
        shutil.copytree(root/'volume',d,dirs_exist_ok=True)
'''
FAKE_OSS = r'''#!/usr/bin/env python3
import json, os, shutil, sys
from pathlib import Path
root=Path(os.environ['FAKE_ROOT']); args=sys.argv[1:]
(root/'oss.jsonl').open('a').write(' '.join(args)+'\n')
while args and args[0] in ('-c','-e'): args=args[2:]
op=args[0]; src=args[1] if len(args)>1 else ''
def local(url):
    return root/'bucket'/url.removeprefix('oss://bucket/')
if op == 'cp':
    dst=args[2]
    if src.startswith('oss://'):
        Path(dst).parent.mkdir(parents=True,exist_ok=True)
        candidates=list((root/'bucket').rglob(Path(src).name))
        shutil.copy2(candidates[0] if candidates else local(src),dst)
    else: local(dst).parent.mkdir(parents=True,exist_ok=True); shutil.copy2(src,local(dst))
elif op == 'stat':
    if not local(src).exists(): sys.exit(1)
'''

class BackupTests(unittest.TestCase):
    def setUp(self):
        self.tmp=tempfile.TemporaryDirectory(); self.root=Path(self.tmp.name)
        self.addCleanup(self.tmp.cleanup)
        (self.root/'bin').mkdir(); (self.root/'volume').mkdir()
        (self.root/'volume/camp.sqlite3').write_bytes(b'db')
        (self.root/'volume/uploads').mkdir(); (self.root/'volume/uploads/a').write_bytes(b'a')
        for n,c in [('docker',FAKE_DOCKER),('ossutil',FAKE_OSS)]:
            p=self.root/'bin'/n; p.write_text(c); p.chmod(0o755)
        self.site=self.root/'site'; self.site.mkdir(); (self.site/'.env').write_text('')
        self.env=dict(os.environ, PATH=str(self.root/'bin')+os.pathsep+os.environ['PATH'], FAKE_ROOT=str(self.root), DEPLOY_DIR=str(self.site), OSS_BUCKET='bucket', OSS_ENDPOINT='https://oss.example.test', OSS_PREFIX='backups')
    def run_(self,*args): return subprocess.run(['bash',str(ROOT/'deploy/backup-oss.sh'),*args],cwd=self.site,env=self.env,text=True,capture_output=True,timeout=20)
    def test_backup_verify_and_restore(self):
        r=self.run_('backup','nightly'); self.assertEqual(r.returncode,0,r.stderr)
        self.assertTrue((self.root/'bucket/backups/nightly.tar.gz').exists())
        self.assertEqual(self.run_('verify','nightly').returncode,0)
        out=self.root/'restore'; r=self.run_('restore','nightly',str(out)); self.assertEqual(r.returncode,0,r.stderr)
        self.assertEqual((out/'camp.sqlite3').read_bytes(),b'db'); self.assertEqual((out/'uploads/a').read_bytes(),b'a')
        self.assertNotEqual(self.run_('restore','nightly',str(out)).returncode,0)
        (self.root/'bucket/backups/nightly.tar.gz').write_bytes(b'corrupt')
        self.assertNotEqual(self.run_('verify','nightly').returncode,0)
        self.assertNotEqual(self.run_('restore','nightly',str(self.root/'bad')).returncode,0)
        self.assertFalse((self.root/'bad').exists())
    def test_rejects_plaintext_endpoint(self):
        env={**self.env,'OSS_ENDPOINT':'http://oss.example.test'}
        r=subprocess.run(['bash',str(ROOT/'deploy/backup-oss.sh'),'verify','x'],cwd=self.site,env=env,text=True,capture_output=True)
        self.assertNotEqual(r.returncode,0)
if __name__ == '__main__': unittest.main()
