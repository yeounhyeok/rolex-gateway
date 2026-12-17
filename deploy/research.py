"""Run the existing shared profile and cron, consuming only ROLEX's local queue.
No Telegram token is sent to a local HTTP server. No upstream Hermes edits.
"""
import asyncio
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import sys
import time

HOME = Path.home()
ROOT = HOME / ".rolex"
AGENT = HOME / ".hermes/hermes-agent"

def bootstrap():
    if not sys.flags.isolated:
        command = json.loads(subprocess.check_output([str(AGENT/".hermes/bin/hermes"),"--print-runtime-command"]))
        os.execv(command[0],[command[0],"-I","-B",str(Path(__file__).resolve()),*sys.argv[1:]])
    for key in ("PYTHONPATH","PYTHONHOME","VIRTUAL_ENV"):
        os.environ.pop(key,None)
    sys.path.insert(0,str(AGENT))
    os.environ.setdefault("HERMES_HOME",str(HOME/".hermes"))
    import hermes_bootstrap

def fetch(path, offset, group):
    db=sqlite3.connect(path.as_uri()+"?mode=rw",uri=True,timeout=2)
    try:
        if offset>0:
            db.execute("UPDATE research_queue SET payload=NULL WHERE uid<? AND payload IS NOT NULL",(offset,))
            db.commit()
        rows=db.execute("SELECT uid,payload FROM research_queue WHERE payload IS NOT NULL ORDER BY uid LIMIT 20").fetchall()
        updates=[]
        for uid,raw in rows:
            u=json.loads(raw)
            m=u.get("message") or u.get("edited_message") or (u.get("callback_query") or {}).get("message") or {}
            if u.get("update_id")!=uid or m.get("chat",{}).get("id")!=group:
                raise ValueError("invalid shared profile scope")
            updates.append(u)
        return updates
    finally:
        db.close()

def install(path,group,marker):
    from telegram.request import HTTPXRequest
    original=HTTPXRequest.do_request
    async def local(self,url,method,request_data=None,**kw):
        name=url.rsplit("/",1)[-1].split("?")[0].lower()
        if name in ("deletewebhook","setmycommands","deletemycommands"):
            return 200,b'{"ok":true,"result":true}'
        if name=="setwebhook":
            raise RuntimeError("Telegram ingress belongs to ROLEX")
        if name!="getupdates":
            return await original(self,url=url,method=method,request_data=request_data,**kw)
        params=request_data.parameters if request_data else {}
        offset=int(params.get("offset") or 0)
        try:
            rows=await asyncio.to_thread(fetch,path,offset,group)
            if not rows:
                await asyncio.sleep(0.7)
            if not marker.exists() or time.time()-marker.stat().st_mtime>10 or marker.read_text()!=str(os.getpid()):
                marker.write_text(str(os.getpid()))
            return 200,json.dumps({"ok":True,"result":rows}).encode()
        except (sqlite3.Error,OSError,ValueError) as exc:
            print("shared queue unavailable",type(exc).__name__,file=sys.stderr,flush=True)
            await asyncio.sleep(2)
            return 503,b'{"ok":false,"description":"local queue unavailable"}'
    HTTPXRequest.do_request=local

async def test():
    import tempfile
    from telegram import Bot
    from telegram.request import HTTPXRequest
    with tempfile.TemporaryDirectory() as tmp:
        path=Path(tmp)/"queue.db"
        marker=Path(tmp)/"heartbeat"
        db=sqlite3.connect(path)
        db.execute("create table research_queue(uid integer primary key,payload text)")
        obj={"update_id":9,"message":{"date":1,"message_id":7,"chat":{"id":-10,"type":"supergroup"},"text":"fixture"}}
        db.execute("insert into research_queue values(9,?)",(json.dumps(obj),))
        db.commit()
        install(path,-10,marker)
        bot=Bot("12345:fixture")
        assert await bot.delete_webhook(drop_pending_updates=True)
        assert (await bot.get_updates(timeout=1))[0].message.text=="fixture"
        assert not await bot.get_updates(offset=10,timeout=1)
        assert marker.is_file() and not db.execute("select payload from research_queue").fetchone()[0]
        db.close()
        print("local PTB queue and ACK verified")

if __name__=="__main__":
    bootstrap()
    if sys.argv[1:]==["test"]:
        asyncio.run(test())
    else:
        from hermes_cli.main import main
        group=json.loads((ROOT/"telegram.json").read_text())["Research"]
        if not isinstance(group,int) or group>=0:
            raise SystemExit("missing shared profile")
        install(ROOT/"rolex.db",group,ROOT/"shared.ok")
        print("ROLEX shared profile: local queue only",file=sys.stderr,flush=True)
        sys.argv=["hermes","gateway","run"]
        sys.exit(main())
