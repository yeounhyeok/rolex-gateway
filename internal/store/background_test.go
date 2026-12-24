package store

import (
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"rolex/internal/telegram"
	"strings"
	"testing"
	"time"
)

func TestBackgroundHandoff(t *testing.T) {
	for _, mode := range []string{"success", "failure", "stop", "lost", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), ".rolex")
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			db, e := Open(dir)
			must(e)
			defer func() { db.Close() }()
			scope := telegram.Scope{Bot: "test_bot", Kind: "topic", Chat: -20, Sender: 42, Thread: 7, Profile: "group", Workspace: "test", Access: "chat"}
			policy := telegram.Policy{Bot: "test_bot", BotID: 11, Chats: map[int64]telegram.Rule{-20: {Profile: "group", Workspace: "test", Access: "chat", Users: map[int64]bool{42: true}, Admins: map[int64]bool{42: true}, Free: true}}}
			_, e = db.db.Exec(`INSERT INTO inbox(seq,bot,uid,scope,session,cmd,body,src,state) VALUES(1,'test_bot',11,?,?,'','train',101,'running'),(2,'test_bot',12,?,?,'/model','api',102,'done');
 INSERT INTO turn_account VALUES(1,'test');
 INSERT INTO route_changes VALUES(1,?,'claude','sonnet'),(2,?,'anthropic-api','claude-haiku-5-5')`, scope.Key(), scope.SessionKey(), scope.Key(), scope.SessionKey(), scope.SessionKey(), scope.SessionKey())
			must(e)
			// Exercise the installed Python SQLite version against a disposable Go DB.
			code := `import sys,os
from pathlib import Path
sys.path.insert(0,'../../deploy')
import background as b
root=Path(sys.argv[1])
mode=sys.argv[2]
args=['/bin/sh','-c','echo private-marker; exit '+('1' if mode=='failure' else '0')]
if os.getenv('ROLEX_UNIT_TEST')=='yes' and mode=='success':
    old=b.subprocess.run
    def isolated(cmd,**kw):
        assert cmd[0]=='systemd-run'
        cmd.insert(1,'--setenv=HOME='+str(root.parent))
        return old(cmd,**kw)
    b.subprocess.run=isolated
    b.launch(root,1,'evaluate metrics',args)
else:
    seq,token=b.reserve(root,1,'evaluate metrics',args)
    if mode not in ('stop','lost'):
        b.run(root,seq,token)
        b.run(root,seq,token)
try:
    b.reserve(root,1,'evaluate metrics',args)
    raise RuntimeError("duplicate launch")
except SystemExit as e:
    assert 'Already registered' in str(e)`
			cmd := exec.Command("python3", "-B", "-c", code, dir, mode)
			if data, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, data)
			}
			if tasks, e := db.BackgroundTasks(); e != nil || len(tasks) > 0 {
				t.Fatal("early follow-up", e)
			}
			_, e = db.db.Exec("UPDATE inbox SET state='done' WHERE seq=1")
			must(e)
			db.Close()
			db, e = Open(dir)
			must(e)
			info := telegram.Input{Scope: scope, UpdateID: 13, MessageID: 103, Command: "/jobs"}
			_, e = db.Accept(info)
			must(e)
			d, e := db.TakeDelivery()
			must(e)
			if !strings.Contains(d.Body, "#3 · 백그라운드") {
				t.Fatal(d.Body)
			}
			must(db.CompleteDelivery(d, 113, false))
			tasks, e := db.BackgroundTasks()
			must(e)
			if len(tasks) != 1 {
				t.Fatal(tasks)
			}
			if mode == "stop" {
				info.UpdateID++
				info.Command = "/stop"
				info.Text = "3"
				a, e := db.Accept(info)
				must(e)
				if !a.Stop {
					t.Fatal("stop ignored")
				}
				must(db.CloseBackground(tasks[0]))
				tasks, e = db.BackgroundTasks()
				must(e)
				if len(tasks) != 1 || !tasks[0].Cancelled {
					t.Fatal("cancel lost")
				}
			} else if mode != "lost" {
				for n := 0; !tasks[0].Finished && n < 50; n++ {
					time.Sleep(100 * time.Millisecond)
					tasks, e = db.BackgroundTasks()
					must(e)
				}
				if !tasks[0].Finished {
					t.Fatal("no result")
				}
				if data, err := os.ReadFile(filepath.Join(dir, "background", "3", "output.log")); err != nil || string(data) != "private-marker\n" {
					t.Fatal("bad output", err)
				}
			}
			must(db.CloseBackground(tasks[0]))
			must(db.CloseBackground(tasks[0]))
			if mode == "revoked" {
				delete(policy.Chats, -20)
			}
			wantModel := "sonnet"
			if mode == "success" {
				// The initiating request resolved the alias before the catalog changed.
				wantModel = "claude-sonnet-5-5"
				_, e = db.db.Exec("INSERT INTO resolved_models(seq,model) VALUES(1,?)", wantModel)
				must(e)
			}
			turn, e := db.ClaimLaneResolved(policy, Any, func(_, name string) string {
				if mode == "success" {
					return "claude-sonnet-6"
				}
				return name
			})
			if mode == "stop" || mode == "lost" {
				if e != sql.ErrNoRows {
					t.Fatal("replayed", e)
				}
				return
			}
			must(e)
			if mode == "revoked" {
				if turn.Native != "" {
					t.Fatal("revoked")
				}
				return
			}
			if mode == "failure" && (!strings.Contains(turn.Text, "미완료 단계부터 자동 재시도") || strings.Contains(turn.Text, "자동 재실행은 진행하지 마세요")) {
				t.Fatal("missing recovery instruction")
			}
			if !turn.Followup || turn.Recovery != (mode == "failure") || turn.Seq != 3 || turn.Job != 0 || turn.Source != 101 || turn.Scope != scope || turn.Backend != "claude" || turn.Model != wantModel || !strings.Contains(turn.Text, "evaluate metrics") || strings.Contains(turn.Text, "private-marker") || strings.Contains(turn.Text, "실패 원인") != (mode == "failure") {
				t.Fatal("wrong handoff", turn)
			}
			if _, e = db.Claim(policy); e != sql.ErrNoRows {
				t.Fatal(e)
			}
		})
	}
}

func TestLocalCompletionPolicy(t *testing.T) {
	for _, tc := range []struct {
		mode                     string
		step, code               int
		notify, queued, recovery bool
		want                     string
	}{
		{"steps", 3, 0, true, false, false, "3회 실행"},
		{"until", 2, 0, true, false, false, "2회 실행"},
		{"steps", 3, 0, false, true, false, "3/3회"},
		{"steps", 2, 75, true, true, true, "실패 원인"},
		{"until", 3, 75, true, true, false, "확인 횟수를 소진"},
		{"until", 1, 2, true, true, true, "실패 원인"},
	} {
		t.Run(tc.mode+tc.want, func(t *testing.T) {
			db, e := Open(t.TempDir() + "/db")
			if e != nil {
				t.Fatal(e)
			}
			defer db.Close()
			scope := telegram.Scope{Bot: "test_bot", Kind: "topic", Chat: -20, Sender: 42, Thread: 7, Profile: "group", Workspace: "test", Access: "chat"}
			_, e = db.db.Exec(`INSERT INTO inbox(seq,bot,uid,scope,session,job,cmd,body,src,state)
    VALUES(1,'test_bot',1,?,?,0,'','launch',101,'done'),(2,'test_bot',-2,?,?,2,'/job','private handoff',101,'background');
    `, scope.Key(), scope.SessionKey(), scope.Key(), scope.SessionKey())
			if e != nil {
				t.Fatal(e)
			}
			_, e = db.db.Exec("INSERT INTO background(seq,parent,anchor,token,result) VALUES(2,1,1,'child',?)", tc.code)
			if e != nil {
				t.Fatal(e)
			}
			_, e = db.db.Exec("INSERT INTO background_policy(seq,mode,step,attempts,delay,notify) VALUES(2,?,?,3,1,?)", tc.mode, tc.step, tc.notify)
			if e != nil {
				t.Fatal(e)
			}
			for range 2 {
				if e = db.CloseBackground(Background{Seq: 2, Token: "child"}); e != nil {
					t.Fatal(e)
				}
			}
			if tc.queued {
				pol := telegram.Policy{Bot: "test_bot", BotID: 11, Chats: map[int64]telegram.Rule{-20: {Profile: "group", Workspace: "test", Access: "chat", Users: map[int64]bool{42: true}, Admins: map[int64]bool{42: true}, Free: true}}}
				turn, e := db.Claim(pol)
				if e != nil || !turn.Followup || turn.Recovery != tc.recovery || !strings.Contains(turn.Text, tc.want) {
					t.Fatal(turn, e)
				}
			} else {
				d, e := db.TakeDelivery()
				if e != nil || !strings.Contains(d.Body, tc.want) || strings.Contains(d.Body, "private") || d.Scope != scope || d.Source != 101 {
					t.Fatal(e, d)
				}
				var n int
				if err := db.db.QueryRow("SELECT count(*) FROM inbox WHERE seq=2 AND state='done' AND NOT EXISTS(SELECT 1 FROM turn_account)").Scan(&n); err != nil || n != 1 {
					t.Fatal(n, err)
				}
			}
			if _, e = db.TakeDelivery(); e != sql.ErrNoRows {
				t.Fatal("duplicate or premature output", e)
			}
		})
	}
}

func TestBackgroundCheckpoint(t *testing.T) {
	db, e := Open(t.TempDir() + "/db")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	v := Turn{Seq: 2, Job: 2, Followup: true, Backend: "codex", IdentityHash: "login", Scope: telegram.Scope{Sender: 42, Chat: -11, Thread: 7}}
	k := v.Scope.Key()
	sk := v.Scope.SessionKey()
	_, e = db.db.Exec(`INSERT INTO inbox(seq,bot,uid,scope,session,job,cmd,body,src,state)
    VALUES(1,'test_bot',1,?,?,1,'/job','launch',101,'done'),(2,'test_bot',-2,?,?,2,'/job','handoff',101,'running');
    INSERT INTO background(seq,parent,anchor,token,result,closed) VALUES(2,1,1,'child',0,unixepoch());
    INSERT INTO bindings VALUES(?,1,'binding',1);
    INSERT INTO codex_threads VALUES('binding','thread','login');
    INSERT INTO confirmed_turns VALUES(1,'binding','codex');
    INSERT INTO outbox(seq,body,state) VALUES(1,'ok','sent');
    INSERT INTO usage VALUES(1,json_object('turnId','turn','prefixKey','key','completedAt',unixepoch(),'last',json_object('totalTokens',17000)))`, k, sk, k, sk, sk)
	if e != nil {
		t.Fatal(e)
	}
	if thread, turn := db.CodexPrefix(v, "key"); thread != "thread" || turn != "turn" {
		t.Fatal(thread, turn)
	}
	if id, _ := db.CodexPrefix(v, "changed"); id != "" {
		t.Fatal("stale profile")
	}
	for _, q := range []string{
		"UPDATE inbox SET session='other' WHERE seq=1",
		"UPDATE inbox SET job=0 WHERE seq=1",
		"UPDATE outbox SET state='unknown'",
		"UPDATE codex_threads SET identity_hash='other'",
		"UPDATE background SET result=1",
		"UPDATE usage SET stats=json_set(stats,'$.last.totalTokens',90000)",
		"UPDATE usage SET stats=json_set(stats,'$.completedAt',unixepoch()-1000)",
		"INSERT INTO inbox(seq,bot,uid,scope,session,job,cmd,body,src,state) SELECT 3,bot,3,scope,session,1,'/continue','',src,'queued' FROM inbox WHERE seq=1",
		"INSERT INTO inbox(seq,bot,uid,scope,session,job,cmd,body,src,state) SELECT 3,bot,3,scope,session,3,'/job','',src,'background' FROM inbox WHERE seq=1; INSERT INTO background(seq,parent,anchor,token) VALUES(3,1,1,'sibling')",
	} {
		if _, e = db.db.Exec("SAVEPOINT test; " + q); e != nil {
			t.Fatal(e)
		}
		if id, _ := db.CodexPrefix(v, "key"); id != "" {
			t.Fatal("checkpoint escaped boundary", q)
		}
		if _, e = db.db.Exec("ROLLBACK TO test; RELEASE test"); e != nil {
			t.Fatal(e)
		}
	}
}

func TestBackgroundInheritsParentLaneAndOrder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".rolex")
	db, e := Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { db.Close() }()
	scope := telegram.Scope{Bot: "test_bot", Kind: "topic", Chat: -20, Sender: 42, Thread: 7, Profile: "group", Workspace: "test", Access: "chat"}
	p := telegram.Policy{Bot: "test_bot", BotID: 11, Chats: map[int64]telegram.Rule{-20: {Profile: "group", Workspace: "test", Access: "chat", Users: map[int64]bool{42: true}, Admins: map[int64]bool{42: true}, Free: true}}}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	// 1. General chat turn #1 starts and registers background seq=2 on job=0.
	first := chatTurn(t, db, scope, p, 1, "start job")
	first.Backend = "claude"
	must(db.Finish(first, "started", nil, true))
	d, e := db.TakeDelivery()
	must(e)
	must(db.CompleteDelivery(d, 101, false))

	_, e = db.db.Exec(`INSERT INTO inbox(seq,bot,uid,scope,session,job,cmd,body,src,state)
		VALUES(2,'test_bot',-2,?,?,0,'/job','evaluate step 2',1,'background');
		INSERT INTO background(seq,parent,anchor,token,started) VALUES(2,1,1,'tok-2',unixepoch())`,
		scope.Key(), scope.SessionKey())
	must(e)

	// Plain /stop must leave background running untouched.
	a, e := db.Accept(telegram.Input{Scope: scope, Command: "/stop", UpdateID: 3, MessageID: 3})
	must(e)
	if a.Stop || a.StopActive {
		t.Fatal("plain /stop cancelled background", a)
	}
	d, e = db.TakeDelivery()
	must(e)
	must(db.CompleteDelivery(d, 103, false))

	// 2. While #2 runs in background, chat turn #4 runs on job=0.
	// When #2 finishes while #4 is still running, #2 must wait (serialize on job=0).
	mid := chatTurn(t, db, scope, p, 4, "intervening chat")
	mid.Backend = "claude"
	mid.ModelLabel = "Claude Test"
	_, e = db.db.Exec("UPDATE background SET result=0 WHERE seq=2")
	must(e)
	must(db.CloseBackground(Background{Seq: 2, Token: "tok-2"}))
	if _, e = db.Claim(p); e != sql.ErrNoRows {
		t.Fatalf("follow-up ran concurrently with active job=0 turn: %v", e)
	}
	must(db.Finish(mid, "mid answer", nil, true))
	d, e = db.TakeDelivery()
	must(e)
	must(db.CompleteDelivery(d, 104, false))

	// 3. Now #2 is claimed on job=0, resuming the exact chat native session with ord > mid.Ord.
	follow, e := db.Claim(p)
	must(e)
	if follow.Seq != 2 || follow.Job != 0 || !follow.Followup || !follow.Resume || follow.Native != first.Native || follow.Ord <= mid.Ord {
		t.Fatalf("wrong follow-up claim: %+v (first=%+v mid=%+v)", follow, first, mid)
	}
	follow.Backend = "claude"
	follow.ModelLabel = "Claude Test"
	must(db.Finish(follow, "background answer", nil, true))
	d, e = db.TakeDelivery()
	must(e)
	must(db.CompleteDelivery(d, 102, false))

	// 4. Next chat turn after model switch sees #4 then #2 in chronological ord order.
	_, e = db.Accept(telegram.Input{Scope: scope, Command: "/model", Backend: "codex", Model: "gpt-test", Reply: "ok", FromPicker: true, UpdateID: 5, MessageID: 5})
	must(e)

	after := chatTurn(t, db, scope, p, 6, "what happened?")
	after.Backend = "codex"
	h, e := db.Handoff(after)
	must(e)
	items := decodeExchanges(t, h)
	if len(items) != 3 || items[0].Seq != 1 || items[1].Seq != mid.Seq || items[2].Seq != 2 || !strings.Contains(items[2].Question, "[백그라운드 후속] evaluate step 2") {
		t.Fatalf("wrong handoff order: %+v", items)
	}
	if prevQ := db.PreviousQuestion(after); prevQ != "evaluate step 2" {
		t.Fatalf("wrong previous question: %q", prevQ)
	}
	must(db.CorrectPrevious(after))
	var corrected, midCorrected bool
	must(db.db.QueryRow("SELECT corrected FROM turn_metrics WHERE seq=2").Scan(&corrected))
	must(db.db.QueryRow("SELECT corrected FROM turn_metrics WHERE seq=4").Scan(&midCorrected))
	if !corrected || midCorrected {
		t.Fatalf("wrong correction target: follow=%v mid=%v", corrected, midCorrected)
	}
	must(db.Finish(after, "after answer", nil, true))
	d, e = db.TakeDelivery()
	must(e)
	must(db.CompleteDelivery(d, 106, false))

	// 5. Numbered /job turn inherits its own numbered job lane and resumes it.
	aJob, e := db.Accept(telegram.Input{Scope: scope, Command: "/job", Text: "long job", UpdateID: 7, MessageID: 7})
	must(e)
	jobTurn, e := db.Claim(p)
	must(e)
	jobTurn.Backend = "claude"
	must(db.Finish(jobTurn, "job started", nil, true))
	d, e = db.TakeDelivery()
	must(e)
	must(db.CompleteDelivery(d, 107, false))

	_, e = db.db.Exec(`INSERT INTO inbox(seq,bot,uid,scope,session,job,cmd,body,src,state)
		VALUES(8,'test_bot',-8,?,?,?, '/job','job child',7,'background')`,
		scope.Key(), scope.SessionKey(), aJob.Job)
	must(e)
	_, e = db.db.Exec(`INSERT INTO background(seq,parent,anchor,token,result) VALUES(8,?,?, 'tok-8', 0)`,
		jobTurn.Seq, jobTurn.Seq)
	must(e)
	must(db.CloseBackground(Background{Seq: 8, Token: "tok-8"}))
	jobFollow, e := db.Claim(p)
	must(e)
	if jobFollow.Seq != 8 || jobFollow.Job != aJob.Job || !jobFollow.Followup || !jobFollow.Resume || jobFollow.Native != jobTurn.Native {
		t.Fatalf("wrong numbered job follow-up: %+v (parent=%+v)", jobFollow, jobTurn)
	}
	must(db.Finish(jobFollow, "job child answer", nil, true))
	d, e = db.TakeDelivery()
	must(e)
	must(db.CompleteDelivery(d, 108, false))

	// 6. Legacy migration moves open job=seq background rows onto anchor's job.
	_, e = db.db.Exec(`INSERT INTO inbox(seq,bot,uid,scope,session,job,cmd,body,src,state)
		VALUES(9,'test_bot',-9,?,?,9,'/job','legacy bg',1,'background')`,
		scope.Key(), scope.SessionKey())
	must(e)
	_, e = db.db.Exec(`INSERT INTO background(seq,parent,anchor,token,started) VALUES(9,1,1,'tok-9',unixepoch())`)
	must(e)
	db.Close()
	db, e = Open(dir)
	must(e)
	var migratedJob int64
	must(db.db.QueryRow("SELECT job FROM inbox WHERE seq=9").Scan(&migratedJob))
	if migratedJob != 0 {
		t.Fatalf("legacy open background job=%d, want 0", migratedJob)
	}
	// /stop 9 cancels the migrated job=0 background row without deleting job=0 bindings.
	stopBg, e := db.Accept(telegram.Input{Scope: scope, Command: "/stop", Text: "9", UpdateID: 10, MessageID: 10})
	must(e)
	if !stopBg.Stop || stopBg.StopActive {
		t.Fatalf("unexpected stop result for queued/background: %+v", stopBg)
	}
	var bgState string
	must(db.db.QueryRow("SELECT state FROM inbox WHERE seq=9").Scan(&bgState))
	if bgState != "cancelled" {
		t.Fatalf("background state=%s, want cancelled", bgState)
	}
	var hasChatBinding bool
	must(db.db.QueryRow("SELECT EXISTS(SELECT 1 FROM bindings WHERE scope=? AND job=0)", scope.SessionKey()).Scan(&hasChatBinding))
	if !hasChatBinding {
		t.Fatal("/stop <bgSeq> deleted job=0 binding while background was not running")
	}
}

func TestBackgroundContextRespectsRetainedTranscript(t *testing.T) {
	db, scope, policy := chatDB(t)
	finish := func(turn Turn, answer string) {
		turn.Backend = "claude"
		turn.LastUsage = []byte(`{"input_tokens":12,"cache_read_input_tokens":13,"cache_creation_input_tokens":0,"output_tokens":8}`)
		ensure(t, db.Finish(turn, answer, nil, true))
		d, err := db.TakeDelivery()
		ensure(t, err)
		ensure(t, db.CompleteDelivery(d, 300+turn.Seq, false))
	}
	first := chatTurn(t, db, scope, policy, 1, "question")
	finish(first, "launched")
	_, err := db.db.Exec(`INSERT INTO inbox(seq,bot,uid,scope,session,job,cmd,body,src,state)
		VALUES(2,'test_bot',-2,?,?,0,'/job','verify counts',1,'background');
		INSERT INTO background(seq,parent,anchor,token,started,result) VALUES(2,1,1,'tok',unixepoch(),0)`, scope.Key(), scope.SessionKey())
	ensure(t, err)
	ensure(t, db.CloseBackground(Background{Seq: 2, Token: "tok"}))
	follow, err := db.Claim(policy)
	ensure(t, err)
	follow.Backend = "claude"
	check := func(v Turn, wants ...string) {
		t.Helper()
		h, err := db.BackgroundContext(&v)
		ensure(t, err)
		if len(wants) == 0 && h != "" {
			t.Fatal("duplicate", h)
		}
		for _, w := range wants {
			if !strings.Contains(h, w) {
				t.Fatal("missing handoff", w, h)
			}
		}
	}
	if !follow.Resume || !strings.Contains(follow.Text, "verify counts") {
		t.Fatal("missing task")
	}
	check(follow)
	other := follow
	other.Alternate = true
	check(other, "question", "launched")
	finish(follow, "verified")
	next := chatTurn(t, db, scope, policy, 3, "continue")
	next.Backend = "claude"
	check(next)
	other = next
	other.Backend = "codex"
	check(other, "verified")
	_, err = db.db.Exec("UPDATE context_samples SET compacted=1 WHERE seq=2")
	ensure(t, err)
	check(next, "verified")
}
