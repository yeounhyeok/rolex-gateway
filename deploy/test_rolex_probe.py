from contextlib import redirect_stdout, redirect_stderr
import io
import subprocess
import unittest
from unittest.mock import patch

import rolex_probe as probe


class TestProbe(unittest.TestCase):
    def test_real_shell_limit_and_partial_failure(self):
        with patch.dict(probe.CHECKS, {'fixture': "printf 'a\\nb\\nc\\n'", 'broken': 'exit 33'}):
            text, ok = probe.probe('local', probe.script(['fixture','broken'], 2))
        self.assertFalse(ok)
        self.assertIn('a\nb\n+1 more', text)
        self.assertIn('unavailable rc=33', text)

    def test_local_linux(self):
        text, ok = probe.probe('local', probe.script(['load','disk'], 8))
        self.assertTrue(ok)
        self.assertIn('MemTotal:', text)
        self.assertIn('[disk]', text)

    @patch('rolex_probe.aliases', return_value={'alpha','beta'})
    @patch('rolex_probe.subprocess.run')
    def test_one_call_per_host(self, run, aliases):
        run.return_value = subprocess.CompletedProcess([],0,'ok')
        with redirect_stdout(io.StringIO()):
            self.assertEqual(probe.main(['alpha','beta','alpha','-c','load,disk,gpu,docker,failed,top']),0)
        self.assertEqual(run.call_count, 2)
        for args, kwargs in run.call_args_list:
            self.assertIn('-oBatchMode=yes',args[0])
            self.assertIn('-oStrictHostKeyChecking=yes',args[0])
            self.assertNotIn('shell',kwargs)
            self.assertEqual(kwargs['input'].count('printf \'['),6)

    @patch('rolex_probe.aliases', return_value={'alpha'})
    @patch('rolex_probe.subprocess.run')
    def test_no_dynamic_code(self, run, aliases):
        for args in (['bad'], ['alpha;id'], ['-oProxyCommand=id'], ['alpha','-c','disk;id'], ['local','--limit','0']):
            with self.assertRaises(SystemExit), redirect_stderr(io.StringIO()):
                probe.main(args)
        run.assert_not_called()


if __name__ == '__main__':
    unittest.main()
