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
        if subprocess.run([sys.executable,'-B',root/'health.py'],capture_output=True).returncode==0 and all(ctl('is-active','--quiet',n,check=False).returncode==0 for n in (h,r)):
            print('direct and shared confirmed',flush=True)
            return True
        time.sleep(2)
    return False
def rollback():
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
    subprocess.run([sys.executable,'-B',src/'research.py','test'],check=True,timeout=30)
    for file in ['enabled','rolex.service','keepalive.sh']:
        if not (legacy/file).is_file():raise SystemExit('missing original')
    first=not override.exists()
    if first and not (root/'enabled').is_file():raise SystemExit('unexpected initial state')
    if override.exists() and override.read_bytes()!=(src/override.name).read_bytes():
        raise SystemExit('existing override differs')
    stamp=str(int(time.time()))
    saved=legacy/stamp
    saved.mkdir(mode=0o700)
    db_idle(saved/'rolex.db')
    for file in (units/r,root/'keepalive.sh',root/'direct',root/'research.py',home/'.hermes/.env'):
        if file.is_file():shutil.copy2(file,saved/file.name)
    changes=first or (root/'research.py').read_bytes()!=(src/'research.py').read_bytes()
    if changes:
        print('draining original receiver',flush=True)
        ctl('stop',h)
    try:
        db_idle()
    except BaseException:
        if changes:ctl('start',h)
        raise
    ctl('stop',r)
    print('old consumer stopped',flush=True)
    try:
        db_idle(saved/'drained.db')
        if (root/'enabled').exists():(root/'enabled').replace(saved/'enabled')
        if first:(root/'cutover').write_text(str(int(time.time())))
        for file in ['research.py','health.py','keepalive.sh']:
            install(src/file,root/file,0o700)
        install(binary,root/'direct',0o700)
        install(src/r,units/r)
        install(src/override.name,override)
        ctl('daemon-reload')
        ctl('start',r)
        if changes:ctl('start','--no-block',h)
        if not ready():raise RuntimeError('heartbeat timeout')
    except BaseException:
        if first:
            print('first handover failed, restoring original',flush=True)
            rollback()
        else:
            for name in ('direct','research.py','keepalive.sh'):
                install(saved/name,root/name,0o700)
            install(saved/r,units/r)
            ctl('daemon-reload')
            ctl('restart',r)
            if changes:ctl('restart',h)
        raise
if __name__=='__main__':
    os.umask(0o077)
    if sys.argv[1:]==['--rollback']:
        rollback()
    elif len(sys.argv)==3 and sys.argv[1]=='--install':
        apply(sys.argv[2])
    else:
        raise SystemExit('use --install <approved build SHA-256> or --rollback')
