"""Rehearse the installed schedule without running commands, models, or Telegram."""
import ast
from contextlib import redirect_stdout
from datetime import datetime
import hashlib
from io import BytesIO, StringIO
import json
from pathlib import Path
import subprocess
import tempfile
from unittest.mock import patch
from urllib.parse import parse_qs

import rolex_cron as rc


def require(cond):
    if not cond:
        raise RuntimeError('scheduler rehearsal failed')


def trial(job, mode):
    due = datetime.fromisoformat(job['next_run_at'])
    # Every write is confined to this copy, including the execution lock.
    with tempfile.TemporaryDirectory() as temp:
        root = Path(temp)
        path = root/'job.json'
        rc.save(root/'telegram.json',dict(Group=-11,Token='fixture'))
        fake = dict(job, chat=-11, name='fixture', prompt='fixture')
        if fake.get('monitor_script'):
            fake['monitor_state'] = dict(last_output_hash=hashlib.sha256(b'same').hexdigest())
        rc.save(path,fake)
        response=BytesIO(json.dumps(dict(ok=True,result=dict(chat=dict(id=-11),message_thread_id=job['thread']))).encode())
        with patch.object(rc,'ROOT',root), patch.object(rc,'now',return_value=due), \
             patch.object(rc,'account') as acct, patch.object(rc,'execute') as execute, \
             patch.object(rc.urllib.request,'urlopen') as send, redirect_stdout(StringIO()):
            acct.return_value.__enter__.return_value=root
            send.return_value=response
            execute.return_value='same' if mode=='unchanged' else 'observation'
            if mode=='execution_error':
                execute.side_effect=RuntimeError('private failure detail')
            if mode=='delivery_error':
                send.side_effect=TimeoutError()
            status=rc.fire(path)
            state=json.loads(path.read_text())
            expected=mode if mode.endswith('_error') else 'ok'
            require(status==int(expected!='ok') and state['last_status']==expected)
            require(state['repeat']['completed']==job['repeat']['completed']+1)
            require(datetime.fromisoformat(state['next_run_at'])>due)
            require(state['last_execution']==('error' if mode=='execution_error' else 'ok'))
            require(state['last_delivery']=={'unchanged':'silent','delivery_error':'unconfirmed'}.get(mode,'sent'))
            calls=execute.call_count
            require(rc.fire(path)==0 and execute.call_count==calls)
            require(send.call_count==int(mode!='unchanged'))
            if mode=='unchanged':
                require(calls==1 and not acct.called)
                return
            payload=parse_qs(send.call_args.args[1].decode())
            require(payload.get('message_thread_id')==(None if job['thread']==1 else [str(job['thread'])]))
            require('private failure detail' not in payload['text'][0])
            if mode=='ok':
                require(acct.called==bool(not job['no_agent']))
            if mode=='delivery_error' and job.get('monitor_script'):
                require(state['monitor_state']==fake['monitor_state'])


def main():
    group=json.loads((rc.ROOT/'telegram.json').read_text())['Group']
    for path in sorted(rc.STATE.glob('*.json')):
        job=json.loads(path.read_text())
        if not job['enabled']:
            continue
        require(job['id']==path.stem and int(job['chat'])==group and job['thread']>=1)
        unit=rc.HOME/'.config/systemd/user'/('rolex-cron@'+path.stem+'.timer')
        require('OnCalendar='+rc.calendar(job)[0] in unit.read_text().splitlines())
        script=job.get('monitor_script') or job.get('script')
        if script:
            folder=rc.BACKUPS if script=='homelab_weekly_backup.sh' else rc.SCRIPTS
            require(Path(script).name==script)
            if script.endswith('.sh'):
                subprocess.run(['/bin/bash','-n',str(folder/script)],check=True,stderr=subprocess.DEVNULL)
            else:
                ast.parse((folder/script).read_text())
        if not job['no_agent']:
            require(bool(job['prompt']))
        for case in ('ok','execution_error','delivery_error'):
            trial(job,case)
        if job.get('monitor_script'):
            trial(job,'unchanged')
        print(path.stem,rc.status(job),'rehearsal OK')


if __name__=='__main__':
    main()
