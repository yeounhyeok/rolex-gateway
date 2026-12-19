import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import background
import stage


class ReleaseTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        binary, play = root/'bin/direct', root/'deploy/install.yml'
        binary.parent.mkdir()
        binary.write_bytes(b'build')
        play.parent.mkdir()
        self.digest = stage.sha(binary)
        play.write_text('    digest: '+self.digest+'\n')
        self.skill = play.parent/'rolex_ops.md'
        self.skill.write_text('guide')
        changes = patch.multiple(stage, repo=root, play=play, binary=binary,
                                 receipt=binary.parent/'tested-release.json')
        changes.start()
        self.addCleanup(changes.stop)
        stage.git('init', '-q')
        stage.git('add', 'deploy')
        stage.git('-c', 'user.email=fixture@example.org', '-c', 'user.name=fixture',
                  '-c', 'commit.gpgsign=false', 'commit', '-qm', 'fixture')
        self.rev = stage.git('rev-parse','HEAD').decode().strip()
        stage.receipt.write_text(json.dumps(dict(digest=self.digest,files=stage.sources())))

    def test_exact_inputs_and_binary_required(self):
        self.assertEqual(stage.checked_release(self.rev)['digest'],self.digest)
        with self.assertRaisesRegex(SystemExit,'revision'):
            stage.checked_release('f'*40)
        self.skill.write_text('edit')
        with self.assertRaisesRegex(SystemExit,'uncommitted'):
            stage.checked_release(self.rev)
        self.skill.write_text('guide')
        stage.binary.write_bytes(b'other')
        with self.assertRaisesRegex(SystemExit,'prepare'):
            stage.checked_release(self.rev)

    def test_queue_passes_commit_to_independent_job(self):
        with patch.object(background,'launch') as launch, patch.object(stage,'wait_ready') as wait:
            stage.queue(77,self.rev)
            launch.assert_called_once()
            root, parent, after, args = launch.call_args.args
            self.assertEqual((root,parent),(stage.activate.root,77))
            self.assertIn(self.digest,after)
            self.assertEqual(args[-2:], ['--release',self.rev])
            self.assertTrue(Path(args[-3]).is_absolute())
            wait.assert_not_called()

    def test_cannot_wait_in_own_worker(self):
        with patch.object(stage,'in_gateway',return_value=True):
            with self.assertRaisesRegex(SystemExit,'--queue'):
                stage.release(self.rev)

    @patch.object(stage,'in_gateway',new=lambda:False)
    def test_drift_during_drain(self):
        def edit(_):
            self.skill.write_text('changed while draining')
        with patch.object(stage,'wait_ready',side_effect=edit), patch.object(stage,'verify') as verify:
            with self.assertRaisesRegex(SystemExit,'during staging'):
                stage.release(self.rev)
            verify.assert_not_called()
