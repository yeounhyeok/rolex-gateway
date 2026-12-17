"""Create a local ROLEX skill tree once. Source files and archived skills are untouched."""
from pathlib import Path
import hashlib
import os
import shutil
import tempfile

def install(home):
    root = home / '.rolex'
    skills = root / 'skills'
    if skills.exists():
        raise SystemExit('existing ROLEX skill tree, no overwrite')
    h = home / '.hermes'
    sources = (h / 'skills', h / 'profiles/research-library-617/skills')
    seen = {}
    with tempfile.TemporaryDirectory(dir=root) as tmp:
        target = Path(tmp)/'skills'
        for source in sources:
            count = 0
            for skill in source.rglob('SKILL.md'):
                parent = skill.parent.relative_to(source)
                if any(part.startswith('.') for part in parent.parts):
                    continue
                if parent in seen or skill.is_symlink():
                    raise SystemExit('ambiguous skill path')
                seen[parent] = skill
                count += 1
                for f in skill.parent.rglob('*'):
                    rel = f.relative_to(source)
                    if any(s in ('.git','__pycache__','.archive','.venv','node_modules') or s.startswith('.env') for s in rel.parts):
                        continue
                    if f.is_symlink():
                        raise SystemExit('unexpected skill symlink')
                    if f.is_file():
                        dst = target/rel
                        dst.parent.mkdir(mode=0o700,parents=True,exist_ok=True)
                        shutil.copyfile(f,dst)
                        dst.chmod(0o700 if os.access(f,os.X_OK) else 0o600)
            print('active skills',count)
        if not seen:
            raise SystemExit('no skills')
        for name,source in seen.items():
            if hashlib.sha256(source.read_bytes()).digest()!=hashlib.sha256((target/name/'SKILL.md').read_bytes()).digest():
                raise SystemExit('copy verification failed')
        target.rename(skills)
        print('verified',len(seen))

if __name__=='__main__':
    os.umask(0o077)
    install(Path.home())
