"""Copy only the initial ROLEX data set. Subsequent deploys preserve local edits."""
from pathlib import Path
import os
import tempfile

SOURCES = ('SOUL.md','memories/USER.md','memories/MEMORY.md',
           'scripts/bw_session_watchdog.py','scripts/oci_cost_check.py',
           'scripts/n4000_watchtower_report.sh')


def seed(home):
    old, root = home/'.hermes', home/'.rolex'
    for rel in SOURCES:
        src, dst = old/rel, root/rel
        dst.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        if dst.is_symlink() or dst.parent.is_symlink():
            raise RuntimeError('unexpected symlink')
        if dst.is_file():
            continue
        if not src.is_file() or src.is_symlink():
            raise RuntimeError('missing migration source '+rel)
        with tempfile.NamedTemporaryFile(dir=dst.parent) as out:
            out.write(src.read_bytes())
            out.flush()
            os.fsync(out.fileno())
            os.link(out.name, dst)
        print('seeded',rel)


if __name__=='__main__':
    os.umask(0o077)
    seed(Path.home())
