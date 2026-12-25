"""Offline fixtures for the actual decoder. Never use chat recordings."""
from pathlib import Path
import subprocess
import tempfile
import unittest
import wave

STT = Path.home()/'.local/share/rolex/stt/bin/python'
SCRIPT = Path(__file__).with_name('media.py').resolve()


@unittest.skipUnless(STT.is_file() and Path('/usr/bin/ffmpeg').is_file(), 'ROLEX audio runtime')
class TestVoice(unittest.TestCase):
    def source(self, directory, ext, length):
        path = directory / ('clip.' + ext)
        subprocess.run(['/usr/bin/ffmpeg', '-v', 'error', '-f', 'lavfi',
                        '-i', f'sine=frequency=220:duration={length}', str(path)],
                       check=True, timeout=20)
        return path

    def test_telegram_and_phone(self):
        for ext in ('ogg', 'm4a', 'wav'):
            with self.subTest(ext=ext), tempfile.TemporaryDirectory() as d:
                root = Path(d)
                clip = self.source(root, ext, 1)
                # The gateway deliberately ignores sender-supplied filenames.
                path = clip.rename(root/'input.audio')
                subprocess.run([STT, '-B', SCRIPT, 'native', path], check=True, timeout=30)
                with wave.open(str(root/'sound.wav')) as f:
                    self.assertEqual((f.getframerate(), f.getnchannels()), (16000, 1))
                    self.assertAlmostEqual(f.getnframes()/16000, 1, delta=.05)
                self.assertFalse((root/'speech.txt').exists())
                self.assertIn('220/220/220', (root/'voice.txt').read_text())
                self.assertTrue((root/'voice.png').read_bytes().startswith(b'\x89PNG'))
                self.assertGreater(len((root/'voice.csv').read_text().splitlines()), 30)

    def test_long_input_is_complete(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            f = self.source(root, 'wav', 301)
            subprocess.run([STT, '-B', SCRIPT, 'native', f], check=True, timeout=60)
            self.assertFalse((root/'sound.wav').exists())
            duration = subprocess.check_output(['/usr/bin/ffprobe', '-v', 'error', '-show_entries',
                'format=duration', '-of', 'csv=p=0', root/'sound.mp3'], text=True)
            self.assertAlmostEqual(float(duration), 301, delta=.2)

    def test_pitch_silence_and_level(self):
        script = """
import numpy as np
import media
time = np.arange(16000) / 16000
tone = np.sin(2 * np.pi * 180 * time)
f = media.contour(np.concatenate([tone, np.zeros(16000), tone * .1]).astype('float32'))
first, middle, last = (f[np.abs(f[:, 0]-s)<.4] for s in (.5,1.5,2.5))
assert np.abs(first[:,1]-180).max() < 1
assert not middle[:,1].any()
assert abs(np.mean(first[:,2])-np.mean(last[:,2])-20)<.1
"""
        subprocess.run([STT, '-B', '-c', script], cwd=SCRIPT.parent, check=True, timeout=20)
