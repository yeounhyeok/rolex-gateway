"""Keep the compatibility gateway's dotenv on user tmpfs. Never log values."""
from pathlib import Path
import ipaddress
import json
import os
import re
import shlex
import stat
import subprocess
import sys
import tempfile
from cryptography.fernet import Fernet

HOME = Path.home()
ENV = HOME/'.hermes/.env'
SESSION = HOME/'.hermes/secrets/bw_session_raw'
KEY = HOME/'.config/rolex/compat-env.key'
CACHE = HOME/'.local/share/rolex-backups/compat-env.enc'
RUNTIME = Path('/run/user')/str(os.getuid())
LIVE = RUNTIME/'rolex-compat'/'.env'


def write(path, data):
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as out:
        out.write(data)
        out.flush()
        os.fsync(out.fileno())
    os.replace(out.name, path)


def private(path):
    info = path.lstat()
    if info.st_uid != os.getuid() or not stat.S_ISREG(info.st_mode) or info.st_mode & 0o077:
        raise ValueError('unsafe file')
    return path.read_bytes()


def vault():
    env = dict(os.environ, BW_SESSION=private(SESSION).decode().strip())
    raw = subprocess.check_output([str(HOME/'.local/bin/bw'), 'get', 'item', 'Hermes .env'],
                                  env=env, timeout=45, stderr=subprocess.DEVNULL)
    item = json.loads(raw)
    if item.get('name') != 'Hermes .env':
        raise ValueError('wrong item')
    fields = []
    for field in item['fields']:
        name = field.get('name')
        if not name:
            continue
        if not re.fullmatch('[a-zA-Z_][a-zA-Z_0-9]*', name):
            raise ValueError('invalid name')
        if not name.startswith('DISCORD_'):
            fields.append(name+'='+shlex.quote(field.get('value') or '')+'\n')
    return ''.join(fields).encode()


def render(raw, host):
    # The local setting always overrides the vault's old wildcard value.
    address = ipaddress.ip_address(host)
    if address not in ipaddress.ip_network('100.64.0.0/10'):
        raise ValueError('missing private address')
    lines = raw.decode().splitlines(keepends=True)
    out = []
    for line in lines:
        if re.match(r'^\s*(?:export\s+)?(?:API_SERVER_HOST|DISCORD_\w+)\s*=', line):
            continue
        out.append(line)
    data = ''.join(out).rstrip()+'\nAPI_SERVER_HOST='+str(address)+'\n'
    if not re.search(r'(?m)^API_SERVER_KEY=[^\s\x27"]',data) or not re.search(r'(?m)^API_SERVER_PORT=8642$', data):
        raise ValueError('missing API settings')
    return data.encode()


def cipher():
    return Fernet(private(KEY).strip())


def verify():
    import yaml
    config=yaml.safe_load((HOME/'.hermes/config.yaml').read_text())['platforms']
    if any(config[k].get('enabled') is not False for k in ('telegram','discord')):
        raise ValueError('legacy chat adapters must be disabled')
    host=subprocess.check_output(['tailscale','ip','-4'],text=True,timeout=10).strip()
    api=config['api_server']
    if not api['enabled'] or api['extra']['host']!=host or not config['webhook']['enabled']:
        raise ValueError('unexpected listener settings')
    if ENV.readlink()!=LIVE or render(private(LIVE),host)!=private(LIVE):
        raise ValueError('invalid live configuration')
    print('Compatibility listeners verified')


def refresh(check=False):
    if subprocess.check_output(['stat','-f','-c','%T',RUNTIME]).strip()!=b'tmpfs':
        raise RuntimeError('runtime directory must use tmpfs')
    host = subprocess.check_output(['tailscale','ip','-4'],text=True,timeout=10).strip()
    if check:
        current, fetched = render(ENV.read_bytes(),host),render(vault(),host)
        if current!=fetched:
            raise ValueError('vault and installed environment differ')
        print('Vaultwarden source verified, no changes')
        return
    if not ENV.is_symlink() or ENV.readlink()!=LIVE:
        raise RuntimeError('unexpected compatibility path')
    LIVE.parent.mkdir(mode=0o700,exist_ok=True)
    info=LIVE.parent.lstat()
    if info.st_uid!=os.getuid() or not stat.S_ISDIR(info.st_mode) or info.st_mode & 0o077:
        raise ValueError('unsafe runtime directory')
    box=cipher()
    try:
        data=render(vault(),host)
    except Exception:
        data=render(box.decrypt(private(CACHE)),host)
        print('Using encrypted last known configuration',file=sys.stderr)
    else:
        write(CACHE,box.encrypt(data))
    write(LIVE,data)
    print('Compatibility runtime environment ready')


if __name__=='__main__':
    os.umask(0o077)
    if sys.argv[1:] not in (['check'],['refresh'],['verify']):
        raise SystemExit('expected check, refresh or verify')
    try:
        if sys.argv[1]=='verify':
            verify()
        else:
            refresh(sys.argv[1]=='check')
    except Exception as err:
        raise SystemExit('Compatibility environment unavailable ('+type(err).__name__+')') from None
