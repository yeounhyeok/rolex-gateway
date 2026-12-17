"""Import only the manual API key. Do not evaluate dotenv as shell code."""
import os
from pathlib import Path
import re
import stat
import tempfile


def install(home):
    root = home / '.rolex'
    source = home / '.rolex/.env'
    if source.is_symlink():
        live = Path('/run/user')/str(os.getuid())/'rolex/.env'
        if source.readlink()!=live:
            raise SystemExit('unexpected dotenv location')
        source = live
    target = root / 'anthropic.key'
    for p in (source, root):
        info = p.lstat()
        if info.st_uid != os.geteuid() or info.st_mode & 0o077 or p.is_symlink():
            raise SystemExit('unsafe source or destination')
    if not stat.S_ISREG(source.stat().st_mode):
        raise SystemExit('invalid env')
    keys = []
    for line in source.read_text().splitlines():
        name, sep, value = line.strip().removeprefix('export ').partition('=')
        if sep and name.strip() == 'ANTHROPIC_API_KEY_MANUAL':
            keys.append(value.strip().strip('"\''))
    if len(keys) != 1 or not re.fullmatch(r'sk-ant-[A-Za-z0-9_-]{32,240}', keys[0]):
        raise SystemExit('expected one Anthropic API key')
    with tempfile.NamedTemporaryFile(dir=root) as f:
        f.write((keys[0]+'\n').encode())
        f.flush()
        os.fsync(f.fileno())
        os.link(f.name, target)


if __name__ == '__main__':
    os.umask(0o077)
    install(Path.home())
