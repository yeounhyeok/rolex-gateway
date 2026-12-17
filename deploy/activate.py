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

home=Path.home()
root=home/'.rolex'
src=Path(__file__).resolve().parent
units=home/'.config/systemd/user'
override=units/'hermes-gateway.service.d/50-rolex.conf'
legacy=home/'.local/share/rolex-backups/direct-20261217'
binary=src.parent/'bin/direct'
r='rolex.service'
h='hermes-gateway.service'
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
def rollback():
    db_idle()
    workers_idle()
    db_idle()
    ctl('stop',r)
    ctl('stop',h)
    if override.exists():override.replace(root/'research-override.disabled')
    install(legacy/'rolex.service',units/r)
    install(legacy/'keepalive.sh',root/'keepalive.sh',0o700)
    install(legacy/'enabled',root/'enabled')
    ctl('daemon-reload')
    ctl('start',h,r)
    subprocess.run([home/'.hermes/hermes-agent/venv/bin/python','-B',root/'launch.py','health'],check=True)
    print('legacy relay restored')
def apply(digest):
    if hashlib.sha256(binary.read_bytes()).hexdigest()!=digest:
        raise SystemExit('build mismatch')
    subprocess.run([binary,'preflight'],check=True)
    if not override.exists() or override.read_bytes()!=(src/override.name).read_bytes():
        raise SystemExit('verify exclusive Telegram polling before installation')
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
        rollback()
    elif len(sys.argv)==3 and sys.argv[1]=='--install':
        apply(sys.argv[2])
    else:
        raise SystemExit('use --install <approved build SHA-256> or --rollback')
