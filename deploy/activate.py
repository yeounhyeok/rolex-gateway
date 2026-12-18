"""Single-host deployment. Stage files first, then hand over the Telegram consumer."""
from pathlib import Path
import os
import time
import sys
import sqlite3
import subprocess
import hashlib
import shutil
import json
import re

home=Path.home()
root=home/'.rolex'
src=Path(__file__).resolve().parent
units=home/'.config/systemd/user'
legacy=home/'.local/share/rolex-backups/direct-20261217'
binary=src.parent/'bin/direct'
r='rolex.service'
def ctl(*args,check=True):
    return subprocess.run(['systemctl','--user',*args],check=check)
def install(file,path,mode=0o600):
    tmp=path.with_name(path.name+'.rolex-stage')
    with tmp.open('xb') as f:
        f.write(file.read_bytes())
        os.fchmod(f.fileno(),mode)
        f.flush()
        os.fsync(f.fileno())
    tmp.replace(path)
def agy_worker(proc, path, argv):
    """Only a direct ROLEX stream reader qualifies. Its children are checked separately."""
    if path != (home/'.local/bin/agy').resolve() or argv[0] != os.fsencode(home/'.local/bin/agy'):
        return False
    args = argv[1:]
    if args[:1] == [b'--conversation'] and len(args) >= 2 and re.fullmatch(
            rb'[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}', args[1]):
        args = args[2:]
    if (args[:1] != [b'--model'] or len(args) != 9 or not re.fullmatch(rb'[a-z0-9][a-z0-9.-]{2,80}',args[1])
            or args[2:] != [b'--input-format', b'stream-json', b'--output-format', b'stream-json',
                             b'--dangerously-skip-permissions', b'--disable-slash-commands', b'']):
        return False
    parent = subprocess.check_output(['systemctl','--user','show','--property=MainPID','--value',r],text=True).strip()
    return (parent.isdigit() and int(parent)>1 and f'PPid:\t{parent}' in (proc/'status').read_text().splitlines()
            and (proc/'cwd').readlink() == root/'scratch/agy')

def workers_idle():
    """Detached subprocesses can outlive a timed-out or completed inbox entry."""
    group=subprocess.check_output(['systemctl','--user','show','--property=ControlGroup','--value',r],text=True).strip()
    if not group:
        return
    if not group.startswith('/') or not group.endswith('/'+r):
        raise SystemExit('unexpected service control group')
    folder=Path('/sys/fs/cgroup'+group)
    for procs in [folder/'cgroup.procs', *folder.glob('**/*/cgroup.procs')]:
        for pid in procs.read_text().split():
            if pid == str(os.getpid()):
                continue  # the read-only restart check may run in rolex.service
            proc=Path('/proc')/pid
            try:
                path=(proc/'exe').readlink()
                exe=path.name
                argv=(proc/'cmdline').read_bytes().split(b'\x00')
            except FileNotFoundError:
                continue
            if exe=='direct' and argv[1:2]==[b'direct']:
                continue
            if exe=='codex' and argv[1:4]==[b'app-server',b'--listen',b'stdio://']:
                continue
            if exe=='codex-code-mode-host' and b'--listen' in argv:
                continue
            if path==(home/'.local/bin/claude').resolve() and (b'--max-turns' in argv or b'auth' in argv):
                continue
            if exe == 'agy':
                try:
                    if agy_worker(proc, path, argv):
                        # A warm reader can stay alive for ten minutes after the last reply.
                        db_idle()
                        continue
                except FileNotFoundError:
                    continue
            raise SystemExit(f'active child process in ROLEX service (pid {pid}), deferring restart')

def restart_check():
    # Do not exit a manually started gateway or one without automatic restart.
    raw=subprocess.check_output(['systemctl','--user','show',r,'-p','MainPID','-p','Restart','-p','ControlGroup'],text=True)
    info=dict(line.split('=',1) for line in raw.splitlines() if '=' in line)
    if (info.get('MainPID')!=str(os.getppid()) or info.get('Restart')!='always'
            or not info.get('ControlGroup','').endswith('/'+r)):
        raise SystemExit('ROLEX is not supervised for automatic restart')
    workers_idle()

def db_idle(backup=None):
    db=sqlite3.connect((root/'rolex.db').as_uri()+'?mode=ro',uri=True)
    try:
        if db.execute("select count(*) from inbox where state in ('queued','running')").fetchone()[0] or db.execute("select count(*) from outbox where state in ('pending','sending')").fetchone()[0]:
            raise SystemExit("live requests in progress")
        if backup:
            snapshot=sqlite3.connect(backup)
            db.backup(snapshot)
            snapshot.close()
    finally:db.close()
def ready(timeout=95):
    deadline=time.monotonic()+timeout
    while time.monotonic()<deadline:
        if subprocess.run([sys.executable,'-B',root/'health.py'],capture_output=True).returncode==0 and ctl('is-active','--quiet',r,check=False).returncode==0:
            print('ROLEX Telegram confirmed',flush=True)
            return True
        time.sleep(2)
    return False
def apply(digest):
    if hashlib.sha256(binary.read_bytes()).hexdigest()!=digest:
        raise SystemExit('build mismatch')
    subprocess.run([binary,'preflight'],check=True)
    # Do not start a second consumer if an obsolete gateway is brought back.
    old = subprocess.check_output(['systemctl','--user','show','hermes-gateway.service',
                                   '-p','ActiveState','--value'], text=True).strip()
    if old not in ('inactive','failed'):
        raise SystemExit('old gateway must be stopped before installation')
    legacy.mkdir(parents=True,exist_ok=True,mode=0o700)
    stamp=str(int(time.time()))
    saved=legacy/stamp
    saved.mkdir(mode=0o700)
    db_idle(saved/'rolex.db')
    for file in (units/r,root/'keepalive.sh',root/'direct',root/'health.py'):
        if file.is_file():shutil.copy2(file,saved/file.name)
    db_idle()
    workers_idle()
    db_idle()
    ctl('stop',r)
    print('old consumer stopped',flush=True)
    try:
        db_idle(saved/'drained.db')
        for file in ['health.py','keepalive.sh']:
            install(src/file,root/file,0o700)
        install(binary,root/'direct',0o700)
        install(src/r,units/r)
        ctl('daemon-reload')
        ctl('start',r)
        if not ready():raise RuntimeError('heartbeat timeout')
    except BaseException:
        for name in ('direct','health.py','keepalive.sh'):
            install(saved/name,root/name,0o700)
        install(saved/r,units/r)
        ctl('daemon-reload')
        ctl('restart',r)
        raise
if __name__=='__main__':
    os.umask(0o077)
    if sys.argv[1:]==['--restart-check']:
        restart_check()
    elif sys.argv[1:]==['--rollback']:
        raise SystemExit('legacy relay retired; deploy a verified direct build with --install and retain the live database')
    elif len(sys.argv)==3 and sys.argv[1]=='--install':
        apply(sys.argv[2])
    else:
        raise SystemExit('use --install <approved build SHA-256>')
