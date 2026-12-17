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
			_, e = db.db.Exec(`INSERT INTO inbox(seq,bot,uid,scope,cmd,body,src,state) VALUES(1,'test_bot',11,?,'','train',101,'running'),(2,'test_bot',12,?,'/model','api',102,'done');
 INSERT INTO turn_account VALUES(1,'test');
 INSERT INTO route_changes VALUES(1,?,'claude','sonnet'),(2,?,'anthropic-api','claude-haiku-5-5')`, scope.Key(), scope.Key(), scope.Key(), scope.Key())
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
			turn, e := db.Claim(policy)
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
			if !turn.Followup || turn.Recovery != (mode == "failure") || turn.Job != 3 || turn.Source != 101 || turn.Scope != scope || turn.Backend != "claude" || turn.Model != "sonnet" || !strings.Contains(turn.Text, "evaluate metrics") || strings.Contains(turn.Text, "private-marker") || strings.Contains(turn.Text, "실패 원인") != (mode == "failure") {
				t.Fatal("wrong handoff", turn)
			}
			if _, e = db.Claim(policy); e != sql.ErrNoRows {
				t.Fatal(e)
			}
		})
	}
}
