import json
import sqlite3
import tempfile
import unittest
from pathlib import Path

import recall


class SearchTest(unittest.TestCase):
    def test_switch_pages_and_merged_text(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            with sqlite3.connect(root/'rolex.db') as db:
                db.executescript("""CREATE TABLE inbox(seq,scope,job,cmd,state,body);
                   CREATE TABLE bindings(scope,job,native);
                   CREATE TABLE confirmed_turns(seq,native);
                   CREATE TABLE outbox(seq,state,body);
                   CREATE TABLE chat_merges(parent,seq);
                   INSERT INTO bindings VALUES('scope',0,'live');
                   INSERT INTO inbox VALUES(1,'scope',0,'','done','request'),
                     (2,'scope',0,'','merged','correction'),(3,'elsewhere',0,'','merged','wrong'),
                     (4,'scope',0,'/skill','done','spec'||char(10)||'user request'),
                     (5,'scope',0,'','done','not sent'),(6,'scope',0,'/skill','running','current');
                   INSERT INTO confirmed_turns VALUES(1,'live'),(4,'live'),(5,'live');
                   INSERT INTO outbox VALUES(1,'sent','first'),(4,'sent','second'),(5,'unknown','wrong');
                   INSERT INTO chat_merges VALUES(1,2),(1,3);""")
            rows=json.loads(recall.before_turn(root,6,6))
            self.assertEqual([4,1],[r['id'] for r in rows])
            self.assertEqual('user request',rows[0]['question'])
            self.assertEqual('request\n\ncorrection',rows[1]['question'])
            self.assertEqual([rows[1]],json.loads(recall.before_turn(root,6,4)))
            self.assertEqual(rows[1]['question'],json.loads(recall.delivered_turn(root,6,1))['question'])

    def test_delivered_turn(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            with sqlite3.connect(root/'rolex.db') as db:
                db.executescript("""CREATE TABLE inbox(seq,scope,job,cmd,state,body);
                   CREATE TABLE bindings(scope,job,native);
                   CREATE TABLE confirmed_turns(seq,native);
                   CREATE TABLE outbox(seq,state,body);
                   INSERT INTO inbox VALUES(1,'here',0,'','done','question'),
                      (2,'here',0,'/status','done',''),(3,'here',0,'','running','active');
                   INSERT INTO bindings VALUES('here',0,'id');
                   INSERT INTO confirmed_turns VALUES(1,'id');
                   INSERT INTO outbox VALUES(1,'sent','long answer');""")
            self.assertEqual('long answer',json.loads(recall.delivered_turn(root,3,1))['answer'])
            with sqlite3.connect(root/'rolex.db', isolation_level=None) as db:
                for sql in ["UPDATE inbox SET scope='other' WHERE seq=1",
                            "UPDATE inbox SET job=9 WHERE seq=1",
                            "UPDATE confirmed_turns SET native='old'",
                            "UPDATE inbox SET cmd='/new' WHERE seq=2",
                            "UPDATE inbox SET state='done' WHERE seq=3",
                            "UPDATE outbox SET state='pending'",
                            "UPDATE outbox SET body='password=hidden'"]:
                    before = list(db.iterdump())
                    db.execute(sql)
                    with self.assertRaises(ValueError,msg=sql):
                        recall.delivered_turn(root,3,1)
                    db.executescript('DROP TABLE inbox;DROP TABLE bindings;DROP TABLE confirmed_turns;DROP TABLE outbox;')
                    db.executescript('\n'.join(before))

    def test_scoped_search(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            s = dict(Bot='hermes_rolex_bot', Profile='main', Chat=-10, Sender=42,
                     Thread=7, Kind='topic', Access='forum-owner')
            scope = json.dumps(s)
            (root/'telegram.json').write_text(json.dumps(dict(Owner=42,Group=-10,Research=-11)))
            man = dict(version=1,requires_live_acl=True,bot=s['Bot'],
                       purpose='history_lookup_only_not_authorization_or_send_targets',
                       routes=[dict(profile='main',chat_id='-10',thread_id='7',kind='topic',legacy_session_id='current')])
            (root/'history.json').write_text(json.dumps(man))
            with sqlite3.connect(root/'state.db') as db:
                db.executescript("""CREATE TABLE sessions(id, user_id, profile_name, origin_json, source,
                  session_key, chat_type, chat_id, thread_id, archived,hidden,auto_archived);
                  CREATE TABLE messages(timestamp,role,content,session_id,active,compacted,_compressed_summary,
                  observed,display_kind,tool_name,tool_calls,tool_call_id,tool_call_uid,tool_call_uids,finish_reason);""")
                for sid,thread in [('older','7'),('current','7'),('wrong','8')]:
                    origin=dict(user_id='42',platform='telegram',chat_type='group',chat_id='-10',thread_id=thread)
                    db.execute("INSERT INTO sessions VALUES(?,'42',NULL,?,'telegram',?,'group','-10','7',0,0,0)",
                               (sid,json.dumps(origin),'agent:main:telegram:group:-10:7'))
                    for value in [sid+' 서버 network','password=bad 서버 network']:
                        db.execute("""INSERT INTO messages VALUES(1000,'user',?,?,0,1,0,0,NULL,NULL,NULL,NULL,NULL,NULL,NULL)""",
                                   (value,sid))
            recall.build(root,root)
            with sqlite3.connect(root/'rolex.db') as db:
                db.executescript("""CREATE TABLE inbox(seq,src,scope,cmd,state,body,created);
                   CREATE TABLE outbox(seq,state,body);""")
                for i in range(1,5):
                    db.execute("INSERT INTO inbox VALUES(?,100,?,'',?,'서버 network',2000)",
                               (i,json.dumps(dict(s,Thread=8)) if i==2 else scope,'running' if i==4 else 'done'))
                db.executescript("""INSERT INTO outbox VALUES(1,'sent','최근 서버 network');
                INSERT INTO outbox VALUES(2,'sent','wrong 서버 network');
                INSERT INTO outbox VALUES(3,'unknown','wrong 서버 network');""")
            for term in ['서버','network']:
                text=str(recall.search(root,4,[term]))
                self.assertIn('최근',text)
                self.assertIn('older',text)
                self.assertNotIn('wrong',text)
                self.assertNotIn('password',text)
            with self.assertRaises(ValueError):
                recall.search(root,1,['서버'])
            with sqlite3.connect(root/'rolex.db') as db:
                db.execute("UPDATE inbox SET cmd='/new' WHERE seq=3")
            self.assertEqual([],recall.search(root,4,['서버'],automatic=True))
            self.assertTrue(recall.search(root,4,['서버']))

    def test_shared_topic_session_column(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            owner = dict(Bot='hermes_rolex_bot', Profile='research-library-617', Chat=-11, Sender=42,
                         Thread=7, Kind='topic', Access='research-owner')
            member = dict(owner, Sender=44)
            shared = json.dumps(dict(Bot='hermes_rolex_bot', Profile='research-library-617', Chat=-11, Sender=0,
                                     Thread=7, Kind='topic', Access='research-owner'))
            with sqlite3.connect(root/'rolex.db') as db:
                db.executescript("""CREATE TABLE inbox(seq,scope,session,job,cmd,state,body);
                   CREATE TABLE bindings(scope,job,native);
                   CREATE TABLE confirmed_turns(seq,native);
                   CREATE TABLE outbox(seq,state,body);
                   CREATE TABLE chat_merges(parent,seq);""")
                db.execute("INSERT INTO bindings VALUES(?,0,'shared-native')", (shared,))
                db.execute("INSERT INTO inbox VALUES(1,?,?,0,'','done','owner question')", (json.dumps(owner), shared))
                db.execute("INSERT INTO inbox VALUES(2,?,?,0,'','running','member question')", (json.dumps(member), shared))
                db.execute("INSERT INTO confirmed_turns VALUES(1,'shared-native')")
                db.execute("INSERT INTO outbox VALUES(1,'sent','owner answer')")
            rows = json.loads(recall.before_turn(root, 2, 2))
            self.assertEqual([1], [r['id'] for r in rows])
            self.assertEqual('owner answer', json.loads(recall.delivered_turn(root, 2, 1))['answer'])

    def test_turn_order_with_background_followup(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            with sqlite3.connect(root/'rolex.db') as db:
                db.executescript("""CREATE TABLE inbox(seq,scope,session,job,cmd,state,body);
                   CREATE TABLE bindings(scope,job,native);
                   CREATE TABLE confirmed_turns(seq,native);
                   CREATE TABLE outbox(seq,state,body);
                   CREATE TABLE turn_order(seq PRIMARY KEY, ord);
                   INSERT INTO bindings VALUES('scope',0,'live');
                   INSERT INTO inbox VALUES
                     (1,'scope','scope',0,'','done','first question'),
                     (2,'scope','scope',0,'/job','done','[ROLEX 백그라운드 #2 종료 코드 0] h\n인계 내용 · run experiment'),
                     (3,'scope','scope',0,'','done','intervening chat'),
                     (4,'scope','scope',0,'','running','follow-up question');
                   INSERT INTO turn_order VALUES(1,1),(3,3),(2,4),(4,5);
                   INSERT INTO confirmed_turns VALUES(1,'live'),(3,'live'),(2,'live');
                   INSERT INTO outbox VALUES(1,'sent','first answer'),(3,'sent','chat answer'),(2,'sent','experiment done');""")
            rows = json.loads(recall.before_turn(root, 4, 4))
            self.assertEqual([2, 3, 1], [r['id'] for r in rows])
            self.assertEqual('[백그라운드 후속] run experiment', rows[0]['question'])
            rows_before_2 = json.loads(recall.before_turn(root, 4, 2))
            self.assertEqual([3, 1], [r['id'] for r in rows_before_2])
            rows_before_3 = json.loads(recall.before_turn(root, 4, 3))
            self.assertEqual([1], [r['id'] for r in rows_before_3])
            self.assertEqual('[백그라운드 후속] run experiment', json.loads(recall.delivered_turn(root, 4, 2))['question'])


if __name__=='__main__':
    unittest.main()
