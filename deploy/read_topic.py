"""Read-only paging for a running ROLEX request in its own research topic."""
import argparse
from datetime import datetime
import json
from pathlib import Path
import sqlite3
from zoneinfo import ZoneInfo

def read(db, group, seq, before, query, message_id=None):
    row=db.execute("select scope,src from inbox where seq=? and state='running'",(seq,)).fetchone()
    if not row or not row[0]:
        raise SystemExit('no active turn')
    scope=json.loads(row[0])
    if (group>=0 or scope.get('Chat')!=group or scope.get('Access')!='research-owner'
            or scope.get('Kind')!='topic' or not scope.get('Thread')):
        raise SystemExit('not a research topic')
    limit=min(row[1],before) if before else row[1]
    rows=db.execute("""SELECT mid,stamp,speaker,body FROM topic_lines
        WHERE chat=? AND thread=? AND mid<? AND body<>'' AND stamp>=CAST(strftime('%s','now') AS INTEGER)-2592000
        AND (? IS NULL OR mid=?) AND instr(lower(speaker||' '||body),lower(?))>0 ORDER BY mid DESC LIMIT 40""",
        (group,scope['Thread'],limit,message_id,message_id,query))
    result=[]
    size=0
    for mid,stamp,speaker,body in rows:
        if result and size+len(body)>5500:
            break
        result.append(dict(id=mid,time=datetime.fromtimestamp(stamp,ZoneInfo('Asia/Seoul')).isoformat(),speaker=speaker,text=body))
        size+=len(body)
    return list(reversed(result))

if __name__=='__main__':
    args=argparse.ArgumentParser(description=__doc__)
    args.add_argument('seq',type=int)
    args.add_argument('--before',type=int)
    args.add_argument('--id',type=int)
    args.add_argument('--find',default='')
    a=args.parse_args()
    root=Path.home()/'.rolex'
    group=json.loads((root/'telegram.json').read_text())['Research']
    db=sqlite3.connect((root/'rolex.db').as_uri()+'?mode=ro',uri=True)
    print(json.dumps(read(db,group,a.seq,a.before,a.find,a.id),ensure_ascii=False))
