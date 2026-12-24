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

    def test_incremental_preview_verifies_prefix(self):
        text = ('start\n기존 기록\n'*9000)+'마지막'
        p = peek.preview(io.StringIO(text), '')
        cursor = p.split('--since ')[-1].rstrip(']')
        self.assertLess(len(p), 2700)
        self.assertIn('변경 없음', peek.preview(io.StringIO(text),cursor))
        more = peek.preview(io.StringIO(text+'\n완료'), cursor)
        self.assertTrue(more.startswith('\n완료'))
        self.assertNotIn('기존',more)
        for other in ['short', 'X'+text[1:], text.replace('기존','변경',1)+'more']:
            self.assertIn('불일치',peek.preview(io.StringIO(other),cursor))
        with self.assertRaises(ValueError):
            peek.preview(io.StringIO(text),'bad')
