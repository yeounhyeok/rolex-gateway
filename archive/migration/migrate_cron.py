"""Single-host handover of the existing KST jobs. No real jobs in the dry run."""
import fcntl
import json
import os
from pathlib import Path
import re
import shutil
import sqlite3
import subprocess
import sys
import time

import yaml
from seed_runtime import seed
from rolex_cron import HOME, ROOT, STATE, SCRIPTS, BACKUPS, calendar, now, save, write
from retire_discord import strip_discord

HERE = Path(__file__).resolve().parent
H = HOME / '.hermes'
JOBS = H / 'cron/jobs.json'
CONFIG = H / 'config.yaml'
UNITS = HOME / '.config/systemd/user'
LEGACY = 'hermes-gateway.service'
RETIRED = {'audiomuse_watch.py', 'v5_step10_check.sh'}
OVERRIDE = UNITS / (LEGACY + '.d/60-rolex-api.conf')


def ctl(*args, check=True):
    return subprocess.run(['systemctl', '--user', *args], check=check, capture_output=True)


def api_only(text):
    before = yaml.safe_load(text)
    if 'discord' in before['platforms'] or 'enabled' in before['platforms']['telegram']:
        raise ValueError('unexpected platform settings')
    head, tail = text.split('\nplatforms:\n')
    tail = tail.replace('  telegram:\n', '  telegram:\n    enabled: false\n', 1)
    new = head + '\nplatforms:\n  discord:\n    enabled: false\n' + tail
    before['platforms']['discord'] = {'enabled': False}
    before['platforms']['telegram']['enabled'] = False
    if yaml.safe_load(new) != before:
        raise ValueError('unexpected config diff')
    return new


def prepare(data, group):
    records = {}
    for j in data['jobs']:
        if not j['enabled']:
            continue
        ident = j['id']
        if (not re.fullmatch('[0-9a-f]{12}', ident) or ident in records or
                j['state'] != 'scheduled' or j['repeat']['times'] is not None or
                j.get('monitor_url') or j.get('workdir') or j.get('skills')):
            raise ValueError('unsupported job')
        if j['deliver'] == 'origin' and j['origin']['platform'] == 'telegram':
            chat, thread = int(j['origin']['chat_id']), int(j['origin']['thread_id'])
        else:
            platform, chat, thread = j['deliver'].split(':')
            if platform != 'telegram':
                raise ValueError('unexpected delivery')
            chat, thread = int(chat), int(thread)
        if chat != group or thread <= 0:
            raise ValueError('unexpected destination')
        script = j.get('monitor_script') or j.get('script')
        if script in RETIRED:
            continue
        if script:
            folder = BACKUPS if script == 'homelab_weekly_backup.sh' else SCRIPTS
            if not re.fullmatch(r'[\w-]+\.(py|sh)', script) or not (folder / script).is_file():
                raise ValueError('missing script')
        if j.get('monitor_script') and not j.get('monitor_state', {}).get('last_output_hash'):
            raise ValueError('missing change detector baseline')
        rec = {k:j.get(k) for k in ('id','name','prompt','script','monitor_script','monitor_state',
               'no_agent','model','enabled','schedule','repeat','next_run_at','last_run_at','last_status')}
        rec.update(chat=chat, thread=thread)
        when = calendar(rec)[0]
        subprocess.run(['systemd-analyze','calendar',when], stdout=subprocess.DEVNULL, check=True)
        records[ident] = rec
    if len(records) != 5:
        raise ValueError('unexpected active set')
    return records


def timer(record):
    when = calendar(record)[0]
    return f"""[Unit]
Description=ROLEX scheduled task {record['id']}

[Timer]
OnCalendar={when}
AccuracySec=1s
Persistent=true

[Install]
WantedBy=timers.target
"""


def idle(stopped=False):
    state = {'active_agents':0} if stopped else json.loads((H / 'gateway_state.json').read_text())
    if state['active_agents'] or state.get('active_work'):
        raise RuntimeError('legacy agent busy')
    db = sqlite3.connect((H / 'cron/executions.db').as_uri()+'?mode=ro', uri=True)
    try:
        if db.execute('SELECT COUNT(*) FROM executions WHERE finished_at IS NULL').fetchone()[0]:
            raise RuntimeError('legacy job busy')
    finally:
        db.close()


def plan():
    for path in H.glob('profiles/*/cron/jobs.json'):
        if any(j['enabled'] for j in json.loads(path.read_text())['jobs']):
            raise ValueError('additional active profile')
    data = json.loads(JOBS.read_text())
    group = json.loads((ROOT / 'telegram.json').read_text())['Group']
    records = prepare(data, group)
    config = api_only(CONFIG.read_text())
    if list(STATE.glob('*.json')) or list(UNITS.glob('rolex-cron@*.timer')) or OVERRIDE.exists():
        raise RuntimeError('already installed')
    return data, records, config


def migrate():
    seed(HOME)
    plan()
    idle()
    backup = HOME / '.local/share/rolex-backups' / ('cron-' + str(int(time.time())))
    backup.mkdir(mode=0o700, parents=True)
    STATE.mkdir(mode=0o700, exist_ok=True)
    names = []
    installed = False
    ctl('stop', LEGACY)
    try:
        with (H / 'cron/.jobs.lock').open('a') as lock:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            idle(stopped=True)
            data, records, config = plan()
            for path in (JOBS, CONFIG):
                shutil.copy2(path, backup / path.name)
            for filename in ('rolex_cron.py','retire_discord.py','health.py'):
                write(ROOT / filename, (HERE / filename).read_text())
            write(UNITS / 'rolex-cron@.service', (HERE / 'rolex-cron@.service').read_text())
            for ident, record in records.items():
                name = f'rolex-cron@{ident}.timer'
                names.append(name)
                save(STATE / (ident + '.json'), record)
                write(UNITS / name, timer(record))
            # Verify instance expansion, calendar and executable before changing legacy state.
            ctl('daemon-reload')
            ctl('enable', *names)
            stamp = now().isoformat()
            for j in data['jobs']:
                if j.get('enabled') and (j.get('monitor_script') or j.get('script')) in RETIRED:
                    j.update(enabled=False, state='paused', paused_at=stamp, paused_reason='Completed one-off monitor')
                elif j['id'] in records:
                    j.update(enabled=False, state='paused', paused_at=stamp, paused_reason='Transferred to ROLEX')
            data['updated_at'] = stamp
            write(OVERRIDE, (HERE / OVERRIDE.name).read_text())
            write(CONFIG, config)
            strip_discord(H / '.env')
            save(JOBS, data)
            installed = True
        ctl('daemon-reload')
        # After this point never revive an old schedule automatically.
        ctl('start', *names)
        from datetime import datetime
        for ident, record in records.items():
            if datetime.fromisoformat(record['next_run_at']) <= now():
                ctl('start','--no-block', f'rolex-cron@{ident}.service')
    finally:
        if not installed:
            if names:
                ctl('disable', *names, check=False)
            for name in names:
                (UNITS / name).unlink(missing_ok=True)
                (STATE / (name.split('@')[1].split('.')[0]+'.json')).unlink(missing_ok=True)
            if (backup / 'config.yaml').exists():
                shutil.copy2(backup / 'config.yaml', CONFIG)
            OVERRIDE.unlink(missing_ok=True)
            ctl('daemon-reload', check=False)
        ctl('start','--no-block',LEGACY)
    print('ROLEX timers installed',len(names),'backup',backup.name)


if __name__ == '__main__':
    os.umask(0o077)
    if sys.argv[1:] == ['--apply']:
        migrate()
    elif not sys.argv[1:]:
        data, records, cfg = plan()
        for rec in records.values():
            print(rec['name'],calendar(rec)[0],rec['next_run_at'], 'topic',rec['thread'])
    else:
        raise SystemExit('usage: migrate_cron.py [--apply]')
