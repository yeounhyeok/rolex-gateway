from datetime import datetime, timedelta
import hashlib
import json
from pathlib import Path
import tempfile
from io import BytesIO
from urllib.parse import parse_qs
import unittest
from unittest.mock import patch

import rolex_cron as rc
from migrate_cron import api_only
from retire_discord import strip_discord


class CronTest(unittest.TestCase):
    def setUp(self):
        self.anchor = datetime.fromisoformat('2026-12-17T15:34:02.403909+09:00')
        self.job = dict(enabled=True, repeat=dict(completed=99), schedule=dict(kind='interval', minutes=30),
                        next_run_at=self.anchor.isoformat(), monitor_script='backup.sh',
                        monitor_state=dict(last_output_hash=hashlib.sha256(b'OK').hexdigest()))

    def test_agent_compaction(self):
        with patch.object(rc, 'account') as account, patch.object(rc, 'execute', return_value='OK') as execute:
            account.return_value.__enter__.return_value = Path('/fixture')
            rc.agent(dict(prompt='test'), '')
            self.assertEqual(execute.call_args.args[3]['CLAUDE_AUTOCOMPACT_PCT_OVERRIDE'], '75')

    def test_account_order(self):
        with tempfile.TemporaryDirectory() as d, patch.object(rc, 'ROOT', Path(d)):
            first, second = 'Claude-1-new', 'Claude-2-new'
            path = Path(d)/'claude-order.json'
            self.assertEqual(rc.account_order(), (second, first))
            for slots in ([first, second], [first], []):
                rc.save(path, dict(slots=slots, expires=rc.time.time()+100))
                self.assertEqual(rc.account_order(), tuple(slots))
            with self.assertRaisesRegex(RuntimeError, 'exhausted'), rc.account():
                self.fail('capped account was selected')
            for slots, expiry in ((['../other'], 100), ([first], -1)):
                rc.save(path, dict(slots=slots, expires=rc.time.time()+expiry))
                self.assertEqual(rc.account_order(), (second, first))

    def test_calendar(self):
        self.assertEqual(rc.calendar(self.job), ('*-*-* *:04/30:02 Asia/Seoul', 1800))
        self.assertFalse(rc.claim(self.job,self.anchor-timedelta(seconds=1)))
        self.assertTrue(rc.claim(self.job,self.anchor+timedelta(hours=3)))
        self.assertFalse(rc.claim(self.job,self.anchor+timedelta(hours=3)))
        self.assertEqual(self.job['next_run_at'],(self.anchor+timedelta(minutes=210)).isoformat())
        self.job.update(schedule=dict(kind='cron',expr='0 4 * * 0'),next_run_at='2026-12-20T04:00:00+09:00')
        self.assertEqual(rc.calendar(self.job), ('Sun *-*-* 04:00:00 Asia/Seoul',604800))

    def test_gate(self):
        with patch.object(rc,'execute',return_value='OK'),patch.object(rc,'agent') as agent:
            self.assertEqual(rc.run(self.job),('',None))
            agent.assert_not_called()
        with patch.object(rc,'execute',return_value='changed'),patch.object(rc,'agent',return_value='done') as agent:
            self.assertEqual(rc.run(self.job)[0],'done')
            agent.assert_called_once()
        with patch.object(rc,'execute',return_value=''),patch.object(rc,'agent') as agent:
            self.job.update(monitor_script=None,script='plain.py',no_agent=True)
            self.assertEqual(rc.run(self.job),('',None))
            agent.assert_not_called()

    def test_ledger(self):
        with tempfile.TemporaryDirectory() as d,patch.object(rc,'now',return_value=self.anchor),patch.object(rc,'run',return_value=('text','pending')) as run,patch.object(rc,'notify',side_effect=TimeoutError):
            path = Path(d)/'job.json'
            rc.save(path,self.job)
            self.assertEqual(rc.fire(path),1)
            self.assertEqual(rc.fire(path),0)
            run.assert_called_once()
            saved = json.loads(path.read_text())
            self.assertEqual(saved['monitor_state'],self.job['monitor_state'])
            self.assertEqual(saved['last_status'],'delivery_error')

    def test_disconnect_preserves_managed_link(self):
        with tempfile.TemporaryDirectory() as d:
            path = Path(d)/'env'
            runtime = Path(d)/'live'
            path.symlink_to(runtime)
            runtime.write_text('KEEP=ok\n')
            strip_discord(path)
            self.assertTrue(path.is_symlink())
            data = 'KEEP=ok\nDISCORD_HOME_CHANNEL=x\n'
            runtime.write_text(data)
            with self.assertRaises(RuntimeError):
                strip_discord(path)
            self.assertTrue(path.is_symlink())
            self.assertEqual(runtime.read_text(), data)

    def test_disconnect(self):
        with tempfile.TemporaryDirectory() as d:
            path = Path(d)/'env'
            path.write_text('KEEP=ok\nexport DISCORD_BOT_TOKEN=example\nDISCORD_HOME_CHANNEL=x\n')
            strip_discord(path)
            self.assertEqual(path.read_text(),'KEEP=ok\n')
        s=api_only('settings: {}\nplatforms:\n  telegram:\n    extra: {}\n  webhook:\n    enabled: true\n')
        self.assertEqual(s.count('enabled: false'),2)
        self.assertIn('webhook:\n    enabled: true',s)

    def test_topic(self):
        with tempfile.TemporaryDirectory() as d, patch.object(rc,'ROOT',Path(d)), patch.object(rc.urllib.request,'urlopen') as send:
            rc.save(Path(d)/'telegram.json',dict(Group=-22,Token='test'))
            for thread in (1,199):
                send.return_value=BytesIO(json.dumps(dict(ok=True,result=dict(chat=dict(id=-22),message_thread_id=thread))).encode())
                rc.notify(dict(name='probe',chat=-22,thread=thread),'sample')
                payload=parse_qs(send.call_args.args[1].decode())
                self.assertEqual(payload.get('message_thread_id'),None if thread==1 else ['199'])
                self.assertEqual(payload['chat_id'],['-22'])
            with self.assertRaises(ValueError):
                rc.notify(dict(name='probe',chat=-23,thread=199),'sample')
            self.assertEqual(send.call_count,2)

    def test_wrong_topic(self):
        with tempfile.TemporaryDirectory() as d, patch.object(rc,'ROOT',Path(d)), patch.object(rc.urllib.request,'urlopen') as send:
            rc.save(Path(d)/'telegram.json',dict(Group=-22,Token='test'))
            send.return_value=BytesIO(b'{"ok":true,"result":{"chat":{"id":-22},"message_thread_id":8}}')
            with self.assertRaisesRegex(RuntimeError,'topic'):
                rc.notify(dict(name='probe',chat=-22,thread=199),'sample')

    def test_retired_timer(self):
        self.job.update(last_status='ok')
        self.assertEqual(rc.status(self.job),'awaiting-first-run')
        self.job.update(enabled=False,retired_at=self.anchor.isoformat())
        self.assertEqual(rc.status(self.job),'retired')
        self.assertFalse(rc.claim(self.job,self.anchor+timedelta(days=10)))

    def test_silent(self):
        with patch.object(rc.urllib.request,'urlopen') as send:
            for s in ('','[SILENT]','  NO_REPLY\n'):
                rc.notify({},s)
            send.assert_not_called()

if __name__ == '__main__':
    unittest.main()
