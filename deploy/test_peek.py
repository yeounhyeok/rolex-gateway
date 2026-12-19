import io
import unittest
import peek


class PreviewTest(unittest.TestCase):
    def test_short_passthrough(self):
        for n in [0, 1, 900, 901, 1200, 1800, 2600]:
            text=('alpha\n테스트.'*300)[:n]
            self.assertEqual(peek.preview(io.StringIO(text)), text)

    def test_large_reads_stay_bounded(self):
        data='first\n'+'x'*1_000_000+'\nERROR: bad request\n'*1000+'\n경고: 확인\n'+'z'*2000+'last'
        p=peek.preview(io.StringIO(data))
        self.assertLess(len(p),2600)
        self.assertTrue(p.startswith('first') and p.endswith('last'))
        self.assertIn('생략',p)
        self.assertEqual(p.count('bad request'),1)
        self.assertIn('경고: 확인',p)
