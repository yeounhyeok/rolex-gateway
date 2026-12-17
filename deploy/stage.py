"""Test and queue a single-consumer update outside the current gateway unit."""
from pathlib import Path
import fcntl
import hashlib
import os
import re
import subprocess
import sys
import tempfile
import time
import activate

repo = Path(__file__).resolve().parent.parent
binary = repo/'bin/direct'
play = repo/'deploy/install.yml'
go = Path.home()/'.local/share/rolex/go1275/go/bin/go'


def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def wait_ready(digest):
    while True:
        if sha(binary) != digest or 'digest: '+digest not in play.read_text():
            raise SystemExit('superseded update')
        try:
            activate.db_idle()
            activate.workers_idle()
            return
        except SystemExit as exc:
            if str(exc) != 'live requests in progress' and not str(exc).startswith('active child process'):
                raise
            time.sleep(5)


def apply(digest):
    wait_ready(digest)
    # activate.apply checks the digest, makes a backup, repeats the idle tests
    # and verifies the heartbeat. Never restart the unit from its own worker.
    while True:
        try:
            activate.apply(digest)
            return
        except SystemExit as exc:
            if str(exc) != 'live requests in progress' and not str(exc).startswith('active child process'):
                raise
            time.sleep(5)
            wait_ready(digest)


def stage():
    with tempfile.TemporaryDirectory(dir=binary.parent) as tmp:
        output = Path(tmp)/'direct'
        def build():
            subprocess.run([go,'build','-trimpath','-buildvcs=false','-o',output,'./cmd/rolex'],check=True,cwd=repo)
            return sha(output)
        digest = build()
        subprocess.run([go,'test','-count=1','./...'],check=True,cwd=repo)
        if build()!=digest:
            raise SystemExit('source changed during tests')
        new,n = re.subn('    digest: [a-f0-9]{64}', '    digest: '+digest, play.read_text())
        if n!=1:
            raise SystemExit('unexpected playbook')
        output.replace(binary)
        play.write_text(new)
    subprocess.run(['systemd-run','--user','--collect','--unit=rolex-update',
                    '/usr/bin/python3','-B',str(Path(__file__).resolve()),'--apply',digest],check=True)
    print('ROLEX staged',digest,flush=True)


if __name__=='__main__':
    with (Path.home()/'.rolex/stage.lock').open('a') as lock:
        fcntl.flock(lock,fcntl.LOCK_EX | (fcntl.LOCK_NB if len(sys.argv)==1 else 0))
        if len(sys.argv)==1:
            stage()
        elif len(sys.argv)==3 and sys.argv[1]=='--apply' and re.fullmatch('[0-9a-f]{64}',sys.argv[2]):
            apply(sys.argv[2])
        else:
            raise SystemExit('run stage.py without options')
