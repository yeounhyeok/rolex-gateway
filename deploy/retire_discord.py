"""Run after the local secrets refresh. Never change the upstream vault."""
import os
from pathlib import Path
import re
import tempfile

def strip_discord(path):
    if not path.exists():
        return
    lines = path.read_bytes().splitlines(keepends=True)
    keep = [s for s in lines if not re.match(rb'^\s*(?:export\s+)?DISCORD_\w+\s*=', s)]
    if keep != lines:
        # The compatibility service filters the runtime copy before this hook.
        # Replacing the link would persist the remaining secrets in the home directory.
        if path.is_symlink():
            raise RuntimeError('refresh the managed environment before startup')
        with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as tmp:
            tmp.write(b''.join(keep))
            tmp.flush()
            os.fsync(tmp.fileno())
        os.replace(tmp.name, path)

if __name__ == '__main__':
    strip_discord(Path.home() / '.hermes/.env')
