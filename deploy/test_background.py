"""Exercise the real runner and production schema without a systemd unit."""
import contextlib
import io
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import background as bg


class LocalSteps(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        (self.root / 'rolex.db').touch()
        self.db = bg.connect(self.root)
        self.addCleanup(self.db.close)
        schema = Path(__file__).resolve().parents[1]/'internal/store/schema.sql'
        self.db.executescript(schema.read_text())
        self.db.executescript("""
            INSERT INTO inbox(seq,bot,uid,scope,cmd,body,src,state)
                VALUES(1,'test',1,'scope','','test',1,'running');
            INSERT INTO turn_account VALUES(1,'test');""")

    def start(self, flags, program):
        args = ['/bin/sh','-eu','-c',program]
        seq, token = bg.reserve(self.root, 1, 'verify', args, bg.options(flags.split()))
        with self.assertRaisesRegex(SystemExit, 'Already registered'):
            bg.reserve(self.root, 1, 'duplicate', args, None)
        bg.run(self.root, seq, token)
        bg.run(self.root, seq, token)
        data = (self.root/'background'/str(seq)/'output.log').read_text()
        return self.db.execute('SELECT result FROM background').fetchone()[0], data

    def test_square(self):
        status, data = self.start('--steps 3 --notify', '''
          test "$ROLEX_STEPS" = 3 && test "$ROLEX_JOB" = 2
          n=2
          if [ "$ROLEX_STEP" -gt 1 ]; then n=$(cat val); fi
          echo "$((n*n))" > val
          cat val
        '''.replace('val', str(self.root / 'val')))
        self.assertEqual((status,data),(0,'4\n16\n256\n'))
        self.assertEqual(self.db.execute('SELECT step FROM background_policy').fetchone(),(3,))
        self.assertEqual(self.db.execute('SELECT job FROM inbox WHERE seq=2').fetchone(), (0,))

    def test_inherits_numbered_job_lane(self):
        with self.db:
            self.db.execute(
                "INSERT INTO inbox(seq,bot,uid,scope,job,cmd,body,src,state) VALUES(2,'test',2,'scope',2,'/job','numbered',2,'running')"
            )
            self.db.execute("INSERT INTO turn_account VALUES(2,'test')")
        seq, token = bg.reserve(self.root, 2, 'followup on job', ['/bin/true'], None)
        self.assertEqual(self.db.execute('SELECT job FROM inbox WHERE seq=?', (seq,)).fetchone(), (2,))

    def test_steps_never_retries_failure(self):
        self.assertEqual(self.start('--steps 5', 'echo "$ROLEX_STEP"; [ "$ROLEX_STEP" != 2 ] || exit 75'),
                         (75,'1\n2\n'))

    @patch('background.time.sleep')
    def test_probe_ready(self, sleep):
        self.assertEqual(self.start('--until 9 --interval 7', 'echo x; [ "$ROLEX_STEP" = 3 ] || exit 75'),
                         (0,'x\nx\nx\n'))
        self.assertEqual(sleep.call_count,2)
        sleep.assert_called_with(7)

    @patch('background.time.sleep')
    def test_probe_pending(self, sleep):
        self.assertEqual(self.start('--until 2 --interval 3', 'echo x; exit 75'),(75,'x\nx\n'))
        sleep.assert_called_once_with(3)

    @patch('background.time.sleep')
    def test_probe_failure(self, sleep):
        self.assertEqual(self.start('--until 6 --interval 3 --notify','echo x; exit 1'),(1,'x\n'))
        sleep.assert_not_called()

    @patch('background.time.sleep')
    def test_stop_between_steps(self, sleep):
        def stop(_):
            with self.db:
                self.db.execute("UPDATE inbox SET state='cancelled' WHERE seq=2")
        sleep.side_effect = stop
        self.assertEqual(self.start('--steps 3 --interval 1', 'echo x'), (None,'x\n'))

    def test_invalid_options(self):
        for flags in ('--steps 0','--until 5','--interval -2','--steps 2 --until 5','--notif','--steps -1'):
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                bg.options(flags.split())

    def test_plain_job(self):
        self.assertEqual(self.start('', 'echo once; exit 75'), (75,'once\n'))

    def test_same_command_from_another_turn(self):
        args = ['/bin/true']
        seq, token = bg.reserve(self.root, 1, 'private handoff', args,
                                bg.options(['--title', 'GPU 재측정','--eta-seconds','1200']))
        self.assertEqual(self.db.execute('SELECT title,estimate FROM background_meta').fetchone(), ('GPU 재측정',1200))
        self.db.executescript("""
            UPDATE inbox SET state='done' WHERE seq=1;
            INSERT INTO inbox(seq,bot,uid,scope,cmd,body,src,state)
                VALUES(3,'test',3,'scope','','another',3,'running');
            INSERT INTO turn_account VALUES(3,'test');""")
        with self.assertRaisesRegex(SystemExit, 'Already registered #2'):
            bg.reserve(self.root,3,'different handoff',args)
        bg.run(self.root,seq,token)
        with self.assertRaisesRegex(SystemExit, 'Already registered #2'):
            bg.reserve(self.root,3,'racing completion',args)
        with self.db:
            self.db.execute('UPDATE background SET closed=unixepoch() WHERE seq=?',(seq,))
            self.db.execute("UPDATE inbox SET state='done' WHERE seq=?",(seq,))
        self.assertGreater(bg.reserve(self.root,3,'next run',args)[0],seq)

    def test_private_paths_rejected_as_status_titles(self):
        for title in ('/tmp/log', 'key=secret', 'hello\nprivate', 'A'*30):
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                bg.options(['--title',title])
