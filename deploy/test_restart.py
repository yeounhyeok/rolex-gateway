import os
import unittest
from unittest.mock import patch

import activate


class RestartCheckTest(unittest.TestCase):
    def test_only_the_supervised_gateway(self):
        info = f'MainPID={os.getppid()}\nRestart=always\nControlGroup=/user.slice/rolex.service\n'
        with patch.object(activate, 'workers_idle') as idle, patch.object(activate.subprocess, 'check_output') as show:
            for invalid in (info.replace('always', 'no'), info.replace(str(os.getppid()), '0'),
                            info.replace('rolex.service', 'other.service')):
                show.return_value = invalid
                with self.assertRaises(SystemExit):
                    activate.restart_check()
            idle.assert_not_called()
            show.return_value = info
            activate.restart_check()
            idle.assert_called_once()
            idle.side_effect = SystemExit('active child')
            with self.assertRaises(SystemExit):
                activate.restart_check()

    def test_self_probe_is_idle_but_a_shell_blocks(self):
        with patch.object(activate.subprocess, 'check_output', return_value='/user.slice/rolex.service'), \
                patch.object(activate.Path, 'glob', return_value=[]), \
                patch.object(activate.Path, 'read_text') as processes, \
                patch.object(activate.Path, 'readlink', return_value=activate.Path('/bin/bash')), \
                patch.object(activate.Path, 'read_bytes', return_value=b'bash\\x00'):
            processes.return_value = str(os.getpid())
            activate.workers_idle()
            processes.return_value += '\n888888'
            with self.assertRaisesRegex(SystemExit, 'active child process'):
                activate.workers_idle()
