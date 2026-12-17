import json
import sqlite3
import time
import unittest
from pathlib import Path
from read_topic import read


class TopicReader(unittest.TestCase):
    def setUp(self):
        self.db=sqlite3.connect(':memory:')
        self.db.create_function("unixepoch",0,lambda:int(time.time()))  # production Go SQLite supports this trigger function
        self.db.executescript((Path(__file__).resolve().parents[1]/'internal/store/schema.sql').read_text())
        self.db.execute("""INSERT INTO inbox(seq,bot,uid,scope,cmd,body,src,state,created)
            VALUES(1,'test',1,?,'','',101,'running',?)""",
            (json.dumps(dict(Chat=-2,Access='research-owner',Kind='topic',Thread=7)),int(time.time())))
        self.db.executemany('INSERT INTO topic_lines VALUES(?,?,?,?,?,?,?)',[
            (-2,7,i,int(time.time()),'peer','line '+str(i),0) for i in range(1,105)])
        self.db.execute("INSERT INTO topic_lines VALUES(-2,8,99,?,'peer','unrelated',0)",(int(time.time()),))

    def test_read(self):
        first=read(self.db,-2,1,None,'')
        self.assertEqual([s['id'] for s in first],list(range(61,101)))
        self.assertEqual(read(self.db,-2,1,first[0]['id'],'')[-1]['id'],60)
        self.assertEqual(read(self.db,-2,1,None,'LINE 55')[0]['id'],55)
        self.assertFalse(read(self.db,-2,1,None,'unrelated'))
        self.assertEqual([x['id'] for x in read(self.db,-2,1,None,'',22)],[22])
        self.assertFalse(read(self.db,-2,1,None,'',101))
        with self.assertRaises(SystemExit):
            read(self.db,-3,1,None,'')
        self.db.execute("UPDATE inbox SET state='done'")
        with self.assertRaises(SystemExit):
            read(self.db,-2,1,None,'')

if __name__=='__main__':
    unittest.main()
