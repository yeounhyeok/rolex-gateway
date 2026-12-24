import json
import sqlite3
import unittest
from pathlib import Path

import usage


class EfficiencyTest(unittest.TestCase):
    def test_provider_counters(self):
        usage1=dict(input_tokens=31,cache_creation_input_tokens=5,cache_read_input_tokens=200,output_tokens=10)
        self.assertEqual(usage.counters('Claude-1-new',json.dumps(usage1)),(36,200,10))
        self.assertIsNone(usage.counters('agy',json.dumps(usage1)))
        self.assertEqual(usage.counters('agy',json.dumps(dict(usage1,agy_version=2))),(36,200,10))
        for raw in [None,'[]','{}','nope',json.dumps(dict(usage1,input_tokens=-1))]:
            self.assertIsNone(usage.counters('Claude-2-new',raw))
        step=dict(inputTokens=4500,cachedInputTokens=4310,outputTokens=100)
        self.assertIsNone(usage.counters('codex',json.dumps(dict(total=step,last=step))))
        self.assertEqual(usage.counters('codex',json.dumps(dict(turn=step,total={}))), (190,4310,100))

    def test_window_boundaries_modes_and_coverage(self):
        db=sqlite3.connect(':memory:')
        self.addCleanup(db.close)
        db.executescript((Path(__file__).resolve().parents[1]/'internal/store/schema.sql').read_text())
        for i,(ts,state,job) in enumerate([(2800,'sent',0),(6399,'sent',0),(6400,'sent',0),
                                          (9000,'pending',0),(9999,'sent',5),(10000,'sent',0)],1):
            db.execute("INSERT INTO inbox(seq,bot,uid,scope,session,job,cmd,body,src,state,created) VALUES(?,'bot',?,'operator','operator',?,'','private',1,'done',?)",(i,i,job,ts))
            db.execute("INSERT INTO turn_account VALUES(?,'codex')",(i,))
            db.execute("INSERT INTO answer_models VALUES(?,'model')",(i,))
            db.execute("INSERT INTO outbox VALUES(?,'private',?,1)",(i,state))
            step=dict(inputTokens=120,cachedInputTokens=100,outputTokens=10)
            db.execute("INSERT INTO usage VALUES(?,?)",(i,json.dumps(dict(turn=step)) if i!=2 else '{}'))
            db.execute("INSERT INTO turn_metrics VALUES(?,'pressure',2,2500,0)",(i,))
        cohorts,missing,_=usage.report(db,1,10000)
        self.assertEqual(missing,[1,0])
        self.assertEqual([len(a) for a in cohorts['all']],[1,2])
        self.assertEqual(len(cohorts['model / job'][1]),1)
        data=usage.summarize(cohorts['model / chat'][1])
        self.assertEqual((data['fresh'],data['tools'],data['handoffs']),(20,2,1))
        self.assertNotIn('private',str(cohorts))
        db.execute("UPDATE turn_account SET slot='Claude-2-new' WHERE seq=3")
        value = dict(input_tokens=10,cache_creation_input_tokens=7,cache_read_input_tokens=4,output_tokens=5)
        db.execute("UPDATE usage SET stats=? WHERE seq=3",(json.dumps(value),))
        groups,_,_=usage.report(db,1,10000,by_mode=True)
        self.assertEqual(usage.summarize(groups['subscription 2'][1])['fresh'],17)
        self.assertEqual(len(groups['model / chat / pressure'][1]),1)
        self.assertNotIn('subscription 1',groups)
        db.execute("UPDATE inbox SET job=0,cmd='/job' WHERE seq=5")
        groups,_,_=usage.report(db,1,10000)
        self.assertEqual(len(groups['model / job'][1]),1)
        self.assertEqual(len(groups['model / chat'][1]),1)

    def test_watch_needs_two_cohorts(self):
        a=usage.summarize([(4000,6000,50,2,1000,'resume',0)]*12)
        b=usage.summarize([(8000,2000,50,8,15000,'pressure',1)]*12)
        self.assertFalse(usage.regressions(dict(a,n=3),b))
        self.assertEqual(usage.regressions(a,b),['fresh','cache','tools','time','corrections'])
