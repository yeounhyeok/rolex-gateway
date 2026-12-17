"""One-time transition for the already migrated API and webhook service."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import time
import yaml

import legacy_env as le

SRC = Path(__file__).resolve().parent
DROP = le.HOME/'.config/systemd/user/hermes-gateway.service.d'
CONFIG = le.HOME/'.hermes/config.yaml'
UNITS = ('10-bitwarden-env.conf','50-rolex.conf')


def quiet():
    state = json.loads((le.HOME/'.hermes/gateway_state.json').read_text())
    if state['active_agents'] or state.get('active_work'):
        raise RuntimeError('legacy gateway is in use')


def main():
    quiet()
    if le.ENV.is_symlink() or le.KEY.exists() or le.CACHE.exists():
        raise RuntimeError('already prepared')
    le.refresh(check=True)
    host = subprocess.check_output(['tailscale','ip','-4'],text=True,timeout=10).strip()
    config = CONFIG.read_text()
    before = yaml.safe_load(config)
    for adapter in ('telegram','discord'):
        if before['platforms'][adapter].get('enabled') is not False:
            raise RuntimeError('chat cutover required')
    api = before['platforms']['api_server']['extra']
    if api['host'] != '0.0.0.0' or api['port'] != 8642:
        raise RuntimeError('verify API settings')
    api['host'] = host
    updated = config.replace('      host: 0.0.0.0\n      port: 8642',
                             '      host: '+host+'\n      port: 8642')
    if yaml.safe_load(updated) != before:
        raise RuntimeError('unexpected config change')

    original = le.private(le.ENV)
    data = le.render(original,host)
    folder = le.CACHE.parent/('compat-'+str(int(time.time())))
    folder.mkdir(mode=0o700)
    le.KEY.parent.mkdir(mode=0o700,parents=True,exist_ok=True)
    with le.KEY.open('xb') as fp:
        fp.write(le.Fernet.generate_key())
    box = le.cipher()
    def seal(path, raw):
        le.write(path,box.encrypt(raw))
        if box.decrypt(le.private(path)) != raw:
            raise RuntimeError('backup verification failed')
    seal(le.CACHE,data)
    seal(folder/'config.yaml.enc',config.encode())
    seal(folder/'.env.enc',original)
    for name in UNITS:
        shutil.copy2(DROP/name,folder/name)
    old = {}
    for path in [le.ENV.with_name('.env.b64'), *le.ENV.parent.glob('.env.bak-*')]:
        if path.is_file() and not path.is_symlink() and path.stat().st_uid == os.getuid():
            old[path]=path.read_bytes()
            seal(folder/(path.name+'.enc'),old[path])
    quiet()
    if CONFIG.read_text()!=config or le.private(le.ENV)!=original:
        raise RuntimeError('configuration changed during preparation')
    le.LIVE.parent.mkdir(mode=0o700,exist_ok=False)
    le.write(le.LIVE,data)
    le.write(le.HOME/'.rolex/legacy_env.py',(SRC/'legacy_env.py').read_bytes())
    link=le.ENV.with_name('.runtime-link')
    link.symlink_to(le.LIVE)
    try:
        link.replace(le.ENV)
        le.write(CONFIG,updated.encode())
        le.verify()
        for name in UNITS:
            le.write(DROP/name,(SRC/name).read_bytes())
    except BaseException:
        le.write(le.ENV,original)
        le.write(CONFIG,config.encode())
        for name in UNITS:
            le.write(DROP/name,(folder/name).read_bytes())
        raise
    for path, raw in old.items():
        if path.read_bytes()==raw:
            path.unlink()
    print('Verified encrypted originals',folder.name,'historical copies',len(old))


if __name__=='__main__':
    os.umask(0o077)
    try:
        main()
    except Exception as exc:
        raise SystemExit('Compatibility migration stopped ('+type(exc).__name__+')') from None
