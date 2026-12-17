"""Start only a reply-only ROLEX worker. No Telegram polling."""
from pathlib import Path
from dotenv import dotenv_values
import hashlib, json, os, re, socket, sys, time
home=Path.home(); base=home/'.rolex'; env=home/'.hermes/.env'
def require(value):
    if not value: raise RuntimeError('relay policy mismatch')
def digest(value):return hashlib.sha256(value.encode()).hexdigest()
def ids(raw):return set(re.split(r'[,\s]+',raw))
def config():
    data=env.read_bytes(); cfg=dotenv_values(env,interpolate=False)
    require(data==env.read_bytes() and env.stat().st_mode & 0o077==0)
    grant=json.loads((base/'route.json').read_text())
    owner=cfg['TELEGRAM_HOME_CHANNEL']; token=cfg['TELEGRAM_BOT_TOKEN']; bot=token.split(':',1)[0]
    require(owner in ids(cfg['TELEGRAM_ALLOWED_USERS']) and digest(owner)==grant['owner'] and digest(bot)==grant['bot'])
    group,=[i for i in ids(cfg['TELEGRAM_ALLOWED_CHATS']) if digest(i)==grant['group'] and i.startswith('-')]
    return dict(Owner=int(owner),Group=int(group),BotID=int(bot),Token=token,Topics=grant['topics'],Since=grant['since'],Digest=hashlib.sha256(data).hexdigest())
def main():
    os.umask(0o077)
    if len(sys.argv)>1 and sys.argv[1]=='health':
        with socket.socket(socket.AF_UNIX) as s:
            s.settimeout(3); s.connect(str(base/'worker.sock'));s.sendall(b'{"Op":"ping"}\n');require(json.loads(s.makefile('rb').readline())['State']=='ready')
        print('ROLEX ready');return
    if len(sys.argv)>1 and sys.argv[1]=='bind':
        e=dotenv_values(env,interpolate=False); owner=e['TELEGRAM_HOME_CHANNEL']; group=os.environ['HERMES_SESSION_CHAT_ID']
        require(os.environ['HERMES_SESSION_PLATFORM']=='telegram' and os.environ['HERMES_SESSION_THREAD_ID']=='7' and os.environ['HERMES_SESSION_USER_ID']==owner and owner in ids(e['TELEGRAM_ALLOWED_USERS']) and group in ids(e['TELEGRAM_ALLOWED_CHATS']) and int(group)<0)
        m=json.loads((base/'history.json').read_text());require(m['bot']=='hermes_rolex_bot')
        topics=sorted(set(int(r['thread_id']) for r in m['routes'] if r['profile']=='main' and str(r['chat_id'])==group and r['kind']=='topic'))
        require(7 in topics and 199 not in topics and any(str(r['chat_id'])==owner and r['kind']=='dm' and r['profile']=='main' for r in m['routes']))
        grant=dict(owner=digest(owner),group=digest(group),bot=digest(e['TELEGRAM_BOT_TOKEN'].split(':',1)[0]),topics=topics)
        path=base/'route.json'
        if not path.exists():
            with path.open('x') as out: json.dump(dict(grant,since=int(time.time())),out);out.flush();os.fsync(out.fileno())
        saved=json.loads(path.read_text());saved.pop('since');require(saved==grant);config();print('policy validated',len(topics));return
    payload=json.dumps(config()).encode();r,w=os.pipe();require(len(payload)<4096);require(os.write(w,payload)==len(payload));os.close(w);os.dup2(r,0);os.close(r)
    os.execve(str(base/'relay'),['relay','relay'],dict(HOME=str(home),PATH=str(home/'.local/bin')+':/usr/local/bin:/usr/bin:/bin',LANG='C.UTF-8',TZ='Asia/Seoul'))
if __name__=='__main__':
    try:main()
    except Exception as exc:sys.exit('relay not ready: '+type(exc).__name__)
