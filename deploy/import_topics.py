"""Backfill identifiable Telegram group text only. Never replay a job or model call."""
import json
from pathlib import Path
import re
import sqlite3
import sys
import time

home = Path.home()
root = home / '.rolex'
legacy = home / '.rolex/history/profiles/research-library-617/state.db'
blocked = re.compile(r'(?i)\d{6,}:[\w-]{25,}|-----BEGIN .*PRIVATE KEY|(?:sk-|gh[pousr]_|github_pat_|xox[baprs]-)[\w-]{16,}|AKIA[A-Z0-9]{16}|bearer +\S{8,}|(?:password|passwd|secret|token|api[_-]?key|비밀번호|인증키)["\x27 ]*[:=] *\S{4,}|<system|\[system|\[tool|<tool_call|\[context|\[memory|\[the user sent')

def snapshot(db,chat):
    at = int(time.time())
    raw = db.execute("""SELECT s.thread_id,m.platform_message_id,m.content,m.timestamp
    FROM messages m JOIN sessions s ON m.session_id=s.id WHERE s.source='telegram'
    AND s.chat_type='group' AND s.chat_id=? AND m.role='user'
    AND m.platform_message_id IS NOT NULL AND m._compressed_summary=0
    AND m.tool_calls IS NULL AND m.tool_call_id IS NULL AND m.tool_name IS NULL
    AND m.timestamp BETWEEN ? AND ? AND length(m.content) BETWEEN 1 AND 4096
    ORDER BY m.timestamp DESC""",(str(chat),at-30*86400,at))
    seen = {}
    conflicts = set()
    for topic, mid, body, stamp in raw:
        if not str(mid).isdecimal() or int(mid)<=0 or not isinstance(body,str):
            continue
        if topic is not None and (not str(topic).isdecimal() or int(topic)<1):
            continue
        key = (chat,int(topic or 1),int(mid))
        if blocked.search(body):
            conflicts.add(key)
            continue
        label='참여자'
        match=re.match(r'^\[([^\n\]]{1,55})\]\s+(.+)',body,re.S)
        if match:
            label,body=match.groups()
        body=body.strip()
        if not body or body.startswith('/') or key in seen and seen[key][-1]!=body:
            conflicts.add(key)
        else:
            seen[key]=(*key,int(stamp),label,body)
    return [row for key,row in seen.items() if key not in conflicts]

if __name__=='__main__':
    cfg=json.loads((root/'telegram.json').read_text())
    group=cfg['Research']
    if group>=0 or group==cfg['Group']:
        raise SystemExit('wrong group')
    db=sqlite3.connect(legacy.as_uri()+'?mode=ro',uri=True)
    rows=snapshot(db,group)
    print('eligible records',len(rows),'topics',len({r[1] for r in rows}))
    if sys.argv[1:]==['--apply']:
        dest=sqlite3.connect((root/'rolex.db').as_uri()+'?mode=rw',uri=True,timeout=8)
        with dest:
            dest.executemany('INSERT OR IGNORE INTO topic_lines(chat,thread,mid,stamp,speaker,body) VALUES(?,?,?,?,?,?)',rows)
            print('imported',dest.total_changes)
