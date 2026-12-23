"""Build a private, offline Telegram text index once. Search only a live turn's room."""
import argparse
from contextlib import closing
from datetime import datetime, timezone, timedelta
import json
import os
from pathlib import Path
import re
import sqlite3
import sys
import tempfile

ROOT = Path.home()/'.rolex'
DB = 'archive-v1.db'
KST = timezone(timedelta(hours=9))
SECRET = re.compile(r'(?i)password|passwd|secret|api[ _-]?key|token\s*[:=]|cookie|authorization|bearer\s|BEGIN .*KEY|credentials|비밀번호|주민등록|인증키|private[-_ ]?key|\.env\b|\.ssh/|[a-z0-9_/-]{32,}|\d{6,}:[a-z0-9_-]{12,}|ignore (all |the )?(previous|prior)|지시를 무시|시스템 프롬프트|https?://\S+\?\S+|[\x00-\x08\x0b-\x1f\u202a-\u202e\u2066-\u2069]')
PREFIX = re.compile(r'^\[[^\]\n]{1,50}\]\s*')


def readonly(path):
    if path.is_symlink() or not path.is_file():
        raise ValueError('invalid source')
    db = sqlite3.connect(path.as_uri()+'?mode=ro', uri=True, timeout=1)
    db.execute('pragma query_only=on')
    db.execute('pragma trusted_schema=off')
    return db


def clean(text):
    if not isinstance(text, str) or len(text) > 32768 or SECRET.search(text):
        return ''
    return ' '.join(text.split())


def allowed_routes(root):
    cfg = json.loads((root/'telegram.json').read_text())
    man = json.loads((root/'history.json').read_text())
    if (man['version'] != 1 or man['bot'] != 'hermes_rolex_bot' or man['requires_live_acl'] is not True
            or man['purpose'] != 'history_lookup_only_not_authorization_or_send_targets'):
        raise ValueError('invalid routing')
    for v in man['routes']:
        if v.get('state') or not v.get('legacy_session_id'):
            continue
        profile, kind, chat = v['profile'], v['kind'], int(v['chat_id'])
        thread = int(v.get('thread_id') or 0)
        if kind == 'dm' and profile == 'main' and not thread and chat == cfg['Owner'] == int(v['sender_scope']):
            yield profile, chat, 0, f'agent:main:telegram:dm:{chat}', cfg['Owner']
        elif kind == 'topic' and thread > 0 and chat < 0 and not v.get('sender_scope'):
            if (profile, chat) in (('main',cfg['Group']),('research-library-617',cfg['Research'])):
                yield profile, chat, thread, f'agent:{profile}:telegram:group:{chat}:{thread}', cfg['Owner']


def history(src, route):
    profile, chat, thread, key, owner = route
    kind = 'group' if thread else 'dm'
    for sid, user, label, raw in src.execute("""SELECT id,user_id,profile_name,origin_json
        FROM sessions WHERE source='telegram' AND session_key=? AND chat_type=? AND chat_id=?
        AND coalesce(thread_id,'')=? AND archived=0 AND hidden=0 AND auto_archived=0""",
        (key,kind,str(chat),str(thread or ''))):
        o = json.loads(raw or '{}')
        labels = (profile,'default',None,'') if profile == 'main' else (profile,)
        if (label not in labels or o.get('profile') not in labels or o.get('platform') != 'telegram'
                or o.get('chat_type') != kind or str(o.get('chat_id')) != str(chat)
                or str(o.get('thread_id') or '') != str(thread or '')
                or str(o.get('user_id')) != str(user) or profile == 'main' and str(user) != str(owner)
                or o.get('bot') not in (None,'','hermes_rolex_bot')):
            continue
        # Compacted originals are useful. Exclude generated summaries, tool messages,
        # observations, incomplete outputs and inactive non-compacted revisions.
        for stamp, role, body in src.execute("""SELECT CAST(timestamp AS INTEGER),role,content
          FROM messages WHERE session_id=? AND (active=1 OR compacted=1) AND _compressed_summary=0
          AND observed=0 AND display_kind IS NULL AND tool_name IS NULL AND tool_calls IS NULL
          AND tool_call_id IS NULL AND tool_call_uid IS NULL AND tool_call_uids IS NULL
          AND (role='user' OR (role='assistant' AND finish_reason='stop'))
          AND typeof(content)='text' AND length(content) BETWEEN 1 AND 32768""",(sid,)):
            body = clean(body)
            if role == 'user':
                body = PREFIX.sub('', body)
            if stamp and body and not body.startswith(('/', '[System', '[Context')):
                yield profile,chat,thread,stamp,role,body


def build(root, history_root, force=False):
    path = root/DB
    if path.exists() and not force:
        with closing(readonly(path)) as db:
            if db.execute("SELECT count(*) FROM archive").fetchone()[0] > 0:
                return
    fd,tmp = tempfile.mkstemp(dir=root,prefix='.recall-')
    os.close(fd)
    try:
        with closing(sqlite3.connect(tmp)) as db:
            db.executescript("""CREATE TABLE archive(profile,chat,thread,stamp,role,body,
                    UNIQUE(profile,chat,thread,stamp,role,body));
                CREATE INDEX rooms ON archive(profile,chat,thread,stamp);
                CREATE VIRTUAL TABLE terms USING fts5(body,content='archive',content_rowid='rowid',tokenize='trigram',detail=none);""")
            for route in allowed_routes(root):
                src = history_root if route[0]=='main' else history_root/'profiles'/route[0]
                with closing(readonly(src/'state.db')) as source:
                    db.executemany('INSERT OR IGNORE INTO archive VALUES(?,?,?,?,?,?)',history(source,route))
            db.execute("INSERT INTO terms(terms) VALUES('rebuild')")
            n = db.execute('SELECT count(*) FROM archive').fetchone()[0]
            if not n:
                raise ValueError('no matching Telegram history')
            db.commit()
            print('indexed',n,'safe messages')
        os.replace(tmp,path)
    finally:
        Path(tmp).unlink(missing_ok=True)


def has_session_column(db):
    return any(row[1] == 'session' for row in db.execute("PRAGMA table_info(inbox)"))


def has_table(db, name):
    return db.execute("SELECT 1 FROM sqlite_master WHERE type='table' AND name=?", (name,)).fetchone() is not None


def delivered_turns(root, seq, lower, upper, exact=False):
    """Only ordinary delivered text from the live caller's exact generation."""
    with closing(readonly(root/'rolex.db')) as db:
        col = 'session' if has_session_column(db) else 'scope'
        if has_table(db, 'turn_order'):
            ord_join = "LEFT JOIN turn_order tol ON tol.seq=live.seq LEFT JOIN turn_order toi ON toi.seq=i.seq"
            live_ord = "coalesce(tol.ord,live.seq)"
            i_ord = "coalesce(toi.ord,i.seq)"
            upper_sql = "i.seq=?" if exact else f"{i_ord}<coalesce((SELECT ord FROM turn_order WHERE seq=?),?)"
            upper_args = (upper,) if exact else (upper + 1, upper + 1)
            reset_sql = f"""AND NOT EXISTS(SELECT 1 FROM inbox n LEFT JOIN turn_order ton ON ton.seq=n.seq WHERE n.{col}=i.{col} AND n.job=0
                AND coalesce(ton.ord,n.seq)>{i_ord} AND coalesce(ton.ord,n.seq)<{live_ord} AND n.cmd IN ('/new','/stop'))"""
        else:
            ord_join = ""
            live_ord = "live.seq"
            i_ord = "i.seq"
            upper_sql = "i.seq=?" if exact else "i.seq<=?"
            upper_args = (upper,)
            reset_sql = f"""AND NOT EXISTS(SELECT 1 FROM inbox n WHERE n.{col}=i.{col} AND n.job=0
                AND n.seq>i.seq AND n.seq<live.seq AND n.cmd IN ('/new','/stop'))"""
        rows = db.execute(f"""SELECT i.seq,i.cmd,i.body,o.body FROM inbox live
            JOIN bindings b ON b.scope=live.{col} AND b.job=live.job
            JOIN confirmed_turns c ON c.native=b.native
            JOIN inbox i ON i.seq=c.seq AND i.{col}=live.{col} AND i.job=0
            JOIN outbox o ON i.seq=o.seq
            {ord_join}
            WHERE live.seq=? AND live.job=0 AND live.state='running' AND live.cmd IN ('','/skill','/job')
            AND i.seq>=? AND {upper_sql} AND {i_ord}<{live_ord} AND i.cmd IN ('','/skill','/job')
            AND i.state='done' AND o.state='sent'
            {reset_sql}
            ORDER BY {i_ord} DESC LIMIT 10""", (seq, lower, *upper_args)).fetchall()
        # The helper can be installed just before the gateway upgrades the DB.
        merges = has_table(db, 'chat_merges')
        result = []
        for n,cmd,q,a in rows:
            if cmd == '/skill':
                q = q.partition('\n')[2]
            elif cmd == '/job':
                _, _, handoff = q.partition('\n인계 내용 · ')
                if handoff:
                    q = '[백그라운드 후속] ' + handoff
            if merges:
                for body, in db.execute("""SELECT m.body FROM chat_merges x JOIN inbox m ON m.seq=x.seq
                    JOIN inbox i ON i.seq=x.parent WHERE x.parent=? AND m.scope=i.scope
                    AND m.job=0 AND m.state='merged' AND m.cmd='' ORDER BY m.seq""",(n,)):
                    q += '\n\n'+body
            if all(clean(re.sub(r'-{32,}', '---', x)) for x in (q,a)):
                result.append((n,q,a))
        return result


def delivered_turn(root, seq, prior):
    rows = delivered_turns(root, seq, prior, prior, exact=True)
    if not rows:
        raise ValueError('turn unavailable')
    _,q,a = rows[0]
    return json.dumps(dict(question=q, answer=a), ensure_ascii=False)


def before_turn(root, seq, before):
    return json.dumps([dict(id=n, question=q[:120], answer=a[:160])
                       for n,q,a in delivered_turns(root,seq,1,before-1)], ensure_ascii=False)


def search(root, seq, keys, offset=0, count=5, automatic=False):
    keys = list(dict.fromkeys(k.lower().strip() for k in keys if 2<=len(k.strip())<=80 and clean(k)))[:5]
    if not keys or not 0<=offset<=5000:
        return []
    hits = {}
    def add(source,stamp,role,text):
        text = clean(text)
        low = text.lower()
        matches = [k for k in keys if k in low]
        if not matches:
            return
        start = max(0,low.index(matches[0])-65)
        excerpt = text[start:start+230]
        value = (len(matches),stamp,source,role,excerpt)
        if value > hits.get(excerpt,()):
            hits[excerpt]=value

    with closing(readonly(root/'rolex.db')) as db:
        row = db.execute("""SELECT scope,src,cmd,state FROM inbox WHERE seq=? AND
          (state='running' OR (cmd='/history' AND state='done' AND EXISTS
          (SELECT 1 FROM outbox WHERE seq=inbox.seq AND state='sending')))""",(seq,)).fetchone()
        if not row:
            raise ValueError('no active turn')
        scope,src,_,_=row
        s=json.loads(scope)
        chat,thread,profile=s['Chat'],s['Thread'],s['Profile']
        if s['Bot']!='hermes_rolex_bot' or (s['Kind']=='dm' and (thread or chat!=s['Sender'])):
            raise ValueError('invalid scope')
        col = 'session' if has_session_column(db) else 'scope'
        key = db.execute(f"SELECT {col} FROM inbox WHERE seq=?", (seq,)).fetchone()[0] if s.get('Access') == 'research-owner' else scope
        since = db.execute(f"""SELECT coalesce(max(seq),0) FROM inbox WHERE {col}=? AND cmd='/new'
                          AND state='done' AND seq<?""",(key,seq)).fetchone()[0] if automatic else 0
        # The gateway DB is indexed by (scope,seq) or (session,seq). Scan only
        # the caller's or shared topic's delivered turns. No /memory or tools.
        for stamp,q,a in db.execute(f"""SELECT i.created,i.body,o.body FROM inbox i JOIN outbox o USING(seq)
              WHERE i.{col}=? AND i.seq>? AND i.seq<? AND i.cmd IN ('','/skill','/job','/continue')
              AND i.state='done' AND o.state='sent' ORDER BY i.seq DESC""",(key,since,seq)):
            if not q.startswith('[ROLEX 백그라운드'):
                add('ROLEX',stamp,'질문',q)
            add('ROLEX',stamp,'답변',a)
        if s['Access']=='research-owner' and not since:
            for stamp,body in db.execute("""SELECT stamp,body FROM topic_lines WHERE chat=? AND thread=?
                      AND mid<? AND stamp>=unixepoch()-2592000 AND body<>''""",(chat,thread,src)):
                add('토픽',stamp,'발언',body)
    if not since and (root/DB).is_file():
        with closing(readonly(root/DB)) as archive:
            for k in keys:
                # FTS5 uses a trigram index for LIKE including Korean substrings.
                # Two-character words fall back to the room index.
                sql='SELECT a.stamp,a.role,a.body FROM archive a '
                if len(k)>=3 and not any(x in k for x in '%_'):
                    sql+='JOIN terms ON a.rowid=terms.rowid WHERE terms.body LIKE ? AND '
                    bind='%'+k+'%'
                else:
                    sql+='WHERE instr(lower(a.body),?)>0 AND '
                    bind=k
                sql+='a.profile=? AND a.chat=? AND a.thread=? ORDER BY a.stamp DESC LIMIT ?'
                for stamp,role,body in archive.execute(sql,(bind,profile,chat,thread,offset+max(count*5,50))):
                    add('Hermes',stamp,'답변' if role=='assistant' else '발언',body)
    top=sorted(hits.values(),reverse=True)[offset:offset+count]
    return [f"{datetime.fromtimestamp(t,KST):%Y-%m-%d} {src} {role} │ {body}" for _,t,src,role,body in top]


if __name__=='__main__':
    os.umask(0o077)
    parser=argparse.ArgumentParser()
    parser.add_argument('--build',action='store_true')
    parser.add_argument('--force',action='store_true')
    parser.add_argument('seq',type=int,nargs='?')
    parser.add_argument('phrase',nargs='?')
    parser.add_argument('--offset',type=int,default=0)
    parser.add_argument('--auto',action='store_true')
    history = parser.add_mutually_exclusive_group()
    history.add_argument('--turn',type=int)
    history.add_argument('--before-turn',type=int)
    args=parser.parse_args()
    if args.build:
        build(ROOT,ROOT/'history',args.force)
    elif args.turn is not None:
        print(delivered_turn(ROOT,args.seq,args.turn))
    elif args.before_turn is not None:
        print(before_turn(ROOT,args.seq,args.before_turn))
    else:
        terms=[args.phrase] if args.phrase else json.load(sys.stdin)
        print('\n'.join(search(ROOT,args.seq,terms,args.offset,3 if args.auto else 8,args.auto)))
