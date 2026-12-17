from pathlib import Path
import tempfile
import unittest

from seed_runtime import SOURCES, seed


class SeedTest(unittest.TestCase):
    def test_keep_local_state(self):
        with tempfile.TemporaryDirectory() as d:
            home=Path(d)
            for rel in SOURCES:
                path=home/'.hermes'/rel
                path.parent.mkdir(parents=True,exist_ok=True)
                path.write_text('old')
            seed(home)
            for rel in SOURCES:
                path=home/'.rolex'/rel
                self.assertEqual(path.read_text(),'old')
                self.assertEqual(path.stat().st_mode&0o777,0o600)
                path.write_text('new')
            (home/'.hermes').rename(home/'away')
            seed(home)
            self.assertTrue(all((home/'.rolex'/rel).read_text()=='new' for rel in SOURCES))
