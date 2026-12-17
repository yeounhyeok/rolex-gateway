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

if '--legacy' in sys.argv:
    state = json.loads((Path.home()/'.hermes/gateway_state.json').read_text())
    # The legacy status file retains individual records written by departed processes.
    connected = {k for k,v in state['platforms'].items() if v.get('state')=='connected'
                 and (v.get('writer_pid')==state['pid'] or Path('/proc',str(v.get('writer_pid'))).exists())}
    if str(state['pid']) != pid('hermes-gateway') or connected != {'api_server','webhook'}:
        raise SystemExit('check legacy API/webhook and disabled adapters')
    print('legacy API, webhook connected. Discord and Telegram adapters off')
