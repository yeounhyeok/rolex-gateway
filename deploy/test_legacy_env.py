import tempfile
from pathlib import Path
import unittest
from unittest.mock import patch
from cryptography.fernet import Fernet
import legacy_env as le


class Compatibility(unittest.TestCase):
    def test_restrict(self):
        host='100.120.0.5'
        raw=b'API_SERVER_HOST=0.0.0.0\nAPI_SERVER_KEY=fixture\nAPI_SERVER_PORT=8642\nDISCORD_UNUSED=1\n'
        data=le.render(raw,host)
        self.assertEqual(data,le.render(data,host))
        self.assertIn(b'API_SERVER_HOST=100.120.0.5\n',data)
        self.assertNotIn(b'DISCORD',data)
        for bad in ('0.0.0.0','127.0.0.1','::','192.168.1.1'):
            with self.assertRaises(ValueError):
                le.render(raw,bad)
        with self.assertRaises(ValueError):
            le.render(b'',host)

    def test_runtime_and_outage(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder=Path(tmp)
            env,live,key,cache=[folder/x for x in ('dotenv','private/.env','key','cache')]
            env.symlink_to(live)
            le.write(key,Fernet.generate_key())
            with patch.multiple(le,ENV=env,LIVE=live,KEY=key,CACHE=cache), \
                    patch.object(le.subprocess,'check_output',side_effect=[b'tmpfs','100.80.0.2']*3), \
                    patch.object(le,'vault',side_effect=[b'API_SERVER_PORT=8642\nAPI_SERVER_KEY=fixture\n',RuntimeError()]):
                le.refresh()
                first=le.private(live)
                self.assertNotIn(b'fixture',cache.read_bytes())
                live.unlink()
                le.refresh()
                self.assertEqual(first,le.private(live))
                self.assertTrue(env.is_symlink())
                env.unlink()
                env.touch()
                with self.assertRaises(RuntimeError):
                    le.refresh()
