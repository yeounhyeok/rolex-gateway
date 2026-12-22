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
			if !turn.Followup || turn.Recovery != (mode == "failure") || turn.Job != 3 || turn.Source != 101 || turn.Scope != scope || turn.Backend != "claude" || turn.Model != wantModel || !strings.Contains(turn.Text, "evaluate metrics") || strings.Contains(turn.Text, "private-marker") || strings.Contains(turn.Text, "실패 원인") != (mode == "failure") {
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
