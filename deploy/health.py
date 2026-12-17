from pathlib import Path
import json
import subprocess
import sys
import time

root = Path.home() / '.rolex'

def pid(name):
    return subprocess.check_output(['systemctl','--user','show',name+'.service','-p','MainPID','--value'],text=True).strip()

owner = pid('rolex')
marker = root / 'poll.ok'
if owner == '0' or not marker.is_file() or marker.read_text()!=owner or time.time()-marker.stat().st_mtime>55:
    raise SystemExit('rolex heartbeat stale or starting')
print('rolex heartbeat OK')

if '--cron' in sys.argv:
    paths = sorted((root / 'cron').glob('*.json'))
    if not paths:
        raise SystemExit('no schedule')
    active = waiting = 0
    for path in paths:
        job = json.loads(path.read_text())
        unit = 'rolex-cron@' + path.stem + '.timer'
        if not job['enabled']:
            if job.get('retired_at') and any(subprocess.call(['systemctl','--user',check,'--quiet',unit])==0
                                             for check in ('is-active','is-enabled')):
                raise SystemExit('retired timer still scheduled: ' + job['name'])
            continue
        active += 1
        if not job.get('last_finished_at') and job['last_status']=='ok':
            waiting += 1
        for check in ('is-active','is-enabled'):
            if subprocess.call(['systemctl','--user',check,'--quiet',unit]):
                raise SystemExit('timer not ready: ' + job['name'])
        if job['last_status'] != 'ok' and not (job['last_status']=='running' and
                subprocess.check_output(['systemctl','--user','show','-p','ActiveState','--value',unit.replace('.timer','.service')],text=True).strip() in ('active','activating')):
            raise SystemExit('check last occurrence: ' + job['name'])
    if not active:
        raise SystemExit('no enabled timers')
    print('rolex timers ready',active,'awaiting first result',waiting)

if '--history' in sys.argv:
    import sqlite3
    from contextlib import closing
    for name in ('history/state.db', 'history/profiles/research-library-617/state.db', 'archive-v1.db'):
        path = root/name
        if not path.is_file() or path.is_symlink():
            raise SystemExit('missing history: '+name)
        with closing(sqlite3.connect(path.as_uri()+'?mode=ro',uri=True)) as db:
            table = 'archive' if name=='archive-v1.db' else 'messages'
            if not db.execute('select 1 from '+table+' limit 1').fetchone():
                raise SystemExit('empty history: '+name)
    print('ROLEX history ready')
