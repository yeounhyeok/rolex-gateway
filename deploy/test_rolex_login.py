import os
from pathlib import Path
import pty
import subprocess
import tempfile
import unittest


class LoginScriptTests(unittest.TestCase):
    script = Path(__file__).with_name('rolex_login.sh')

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name)
        for name in ('.rolex/direct', '.nvm/versions/node/v22.22.0/bin/codex', '.local/bin/agy'):
            exe = self.home / name
            exe.parent.mkdir(parents=True, exist_ok=True)
            exe.write_text('#!/bin/bash\nset -eu\n'
                           'test -z "${CODEX_HOME-}${CLAUDE_CONFIG_DIR-}${ANTHROPIC_API_KEY-}"\n'
                           'echo "${0##*/} $*" >> "$HOME/calls"\n')
            exe.chmod(0o700)
        self.env = dict(HOME=str(self.home), CODEX_HOME='ignored', CLAUDE_CONFIG_DIR='ignored',
                        ANTHROPIC_API_KEY='ignored')

    def test_local_checks_only(self):
        subprocess.run(['/bin/bash',self.script,'status'],env=self.env,capture_output=True,check=True,timeout=5)
        self.assertEqual((self.home/'calls').read_text().splitlines(), [
            'direct accounts status Claude-1-new','direct accounts status Claude-2-new',
            'codex login status','agy login --status'])

    def test_refuse_chat_and_unknown_argument(self):
        for arg in ['both','codex','agy','1','../other']:
            p=subprocess.run(['/bin/bash',self.script,arg],env=self.env,stdin=subprocess.DEVNULL,
                             capture_output=True,timeout=5)
            self.assertNotEqual(p.returncode,0)
        self.assertFalse((self.home/'calls').exists())

    def test_terminal_selection(self):
        master, slave = pty.openpty()
        self.addCleanup(os.close, master)
        self.addCleanup(os.close, slave)
        for arg in ['both','codex','agy']:
            subprocess.run(['/bin/bash',self.script,arg],env=self.env,stdin=slave,stdout=slave,
                           stderr=slave,check=True,timeout=5)
        self.assertEqual((self.home/'calls').read_text().splitlines(), [
            'direct accounts relogin Claude-1-new','direct accounts relogin Claude-2-new',
            'codex login --device-auth','codex login status','agy login --no-browser','agy login --status'])
