from pathlib import Path
import json,os,hashlib,re
from dotenv import dotenv_values
import yaml
home=Path.home()
base=home/'.rolex'
env=home/'.hermes/.env'
def sig(s):return hashlib.sha256(s.encode()).hexdigest()
def ids(s):return set(re.split(r'[,\s]+',s))
def provision():
    assert not env.stat().st_mode & 0o077
    e=dotenv_values(env,interpolate=False)
    grant=json.loads((base/'route.json').read_text())
    owner=e['TELEGRAM_HOME_CHANNEL']
    token=e['TELEGRAM_BOT_TOKEN']
    bot=token.split(':')[0]
    assert owner in ids(e['TELEGRAM_ALLOWED_USERS']) and sig(owner)==grant['owner'] and sig(bot)==grant['bot']
    allowed=ids(e['TELEGRAM_ALLOWED_CHATS'])
    group,=[i for i in allowed if sig(i)==grant['group'] and i.startswith('-')]
    routes=yaml.safe_load((home/'.hermes/config.yaml').read_text())['gateway']['profile_routes']
    shared,=[str(r['chat_id']) for r in routes if r['enabled'] and r['platform']=='telegram' and r['profile']=='research-library-617']
    assert shared in allowed and shared!=group and int(shared)<0
    c=dict(Owner=int(owner),Group=int(group),Research=int(shared),BotID=int(bot),Token=token,Topics=grant['topics'],Since=grant['since'])
    persona=base/'persona.md'
    if not persona.exists():
        with persona.open('x') as output:
            output.write((home/'.hermes/plans/rolex-handoff-20261216/owner-prompt.md').read_text())
    target=base/'telegram.json'
    if target.exists():
        if json.loads(target.read_text())!=c:raise SystemExit('enrollment changed; check before rekey')
    else:
        with target.open('x') as f:json.dump(c,f);f.flush();os.fsync(f.fileno())
    print('enrolled',len(c['Topics']),'topics and one separate research forum')
if __name__=='__main__':
    os.umask(0o077)
    provision()
