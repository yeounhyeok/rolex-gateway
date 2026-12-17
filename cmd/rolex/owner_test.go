package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"rolex/internal/backend/claude"
	"rolex/internal/continuity"
	"rolex/internal/gateway"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"rolex/internal/tgwire"
	"strings"
	"testing"
)

// No real Telegram, credentials or commands from chat. Verify the CLI contract via a stub.
func TestOwnerDefaults(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	bin := filepath.Join(dir, "stub")
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	must(os.WriteFile(bin, []byte(`#!/usr/bin/python3
import sys, os, json
a=sys.argv
home=os.environ["HOME"]
config=os.environ["CLAUDE_CONFIG_DIR"]
if a[1]=="auth":
 print(json.dumps(dict(loggedIn=True,authMethod='claude.ai',apiProvider='firstParty',orgId=os.path.basename(home),email='fixture@example.invalid',configDirectory=config)))
 sys.exit(0)
assert config.startswith(home+"/test/accounts/") and os.getcwd()==os.path.dirname(config)+"/work"
assert a[a.index('--permission-mode')+1]=="bypassPermissions"
assert "--restricted" not in a and a[a.index("--add-dir")+1]==home
tools=a[a.index("--tools")+1].split(",")
assert all(k in tools for k in ("Read","Write","Edit","Bash","Glob","Grep"))
sid=a[-1]
for raw in sys.stdin:
 msg=json.loads(raw)
 assert msg['session_id']==sid
 print(json.dumps(dict(type="system",subtype="init",session_id=sid,permissionMode="bypassPermissions",tools=tools)))
 print(json.dumps(dict(type="result",subtype="success",session_id=sid,result="native "+sid,is_error=False)),flush=True)
`), 0700))
	root := filepath.Join(dir, "test")
	for _, slot := range []string{claude.First, claude.Second} {
		_, e := claude.Native(root, bin, slot, true)
		must(e)
	}
	ctx := context.Background()
	pair, _, e := claude.PairStatus(ctx, root, bin)
	must(e)
	cfg := relayConfig{Owner: 42, Group: -10, Research: -11, BotID: 100, Since: 1, Topics: []int64{1}, Cutover: 2}
	p, owner, topics, e := cfg.scopes()
	must(e)
	for _, name := range []string{"USER.md", "MEMORY.md"} {
		must(os.MkdirAll(filepath.Join(dir, "memories"), 0700))
		must(os.WriteFile(filepath.Join(dir, "memories", name), []byte("fixture"), 0600))
	}
	db, e := store.Open(filepath.Join(dir, "db"))
	must(e)
	defer db.Close()
	g, e := gateway.NewOwnerAgent(db, func() telegram.Policy { return p }, liveProfile(dir, owner, topics, "fixture"), pair, "fake", nil)
	must(e)
	defer g.Close()
	must(g.AttachHistory(owner, dir, filepath.Join(dir, "manifest")))
	checks := map[int64]int{}
	guard := func(chat int64) func(context.Context) bool {
		return func(context.Context) bool { checks[chat]++; return true }
	}
	must(g.AttachHarness(&continuity.Library{}, topics, map[int64]func(context.Context) bool{-10: guard(-10), -11: guard(-11)}))
	i := intake{cfg, db, g, func() {}}
	uid := int64(0)
	send := func(m telegram.Message) (bool, bool) {
		t.Helper()
		uid++
		m.ID = uid + 100
		u := tgwire.Incoming{ID: &uid, Message: &m}
		raw, e := json.Marshal(u)
		must(e)
		must(i.accept(u, raw))
		must(i.accept(u, raw))
		seen, e := db.Seen(p.Bot, uid)
		must(e)
		shared, e := db.ResearchSeen(uid)
		must(e)
		return seen, shared
	}
	msg := telegram.Message{Date: 4, Chat: telegram.Chat{ID: -11, Type: "supergroup", Forum: true}, From: telegram.User{ID: 42}, Thread: 617, Topic: true, Text: "ordinary talk"}
	if a, b := send(msg); a || b {
		t.Fatal("unaddressed")
	}
	msg.Text = "@" + relayName + " hello"
	msg.Entities = []telegram.Entity{{Type: "mention", Length: len(relayName) + 1}}
	other := msg
	other.From.ID = 43
	if a, b := send(other); a || !b {
		t.Fatal("non-owner route")
	}
	other = msg
	other.From.Bot = true
	if a, b := send(other); a || !b {
		t.Fatal("bot route")
	}
	other = msg
	other.ForwardOrigin = json.RawMessage(`{"type":"user"}`)
	if a, b := send(other); a || b {
		t.Fatal("forwarded")
	}
	other = msg
	other.Text = "/job@another_bot job"
	if a, b := send(other); a || b {
		t.Fatal("other bot")
	}
	out := func(m telegram.Message, command bool) string {
		t.Helper()
		if a, b := send(m); !a || b {
			t.Fatal("owner route")
		}
		if !command {
			must(g.Work(ctx))
		}
		var body string
		must(g.Deliver(ctx, func(_ context.Context, d store.Delivery) (int64, error) {
			if d.Scope.Chat != m.Chat.ID || d.Scope.Thread != m.Thread || d.Scope.Sender != 42 {
				t.Fatal("destination")
			}
			body = d.Body
			return 1000 + uid, nil
		}))
		if !command && !strings.HasPrefix(body, "native ") {
			t.Fatal("native yolo", body)
		}
		return body
	}
	first := out(msg, false)
	msg.Text = "reply"
	msg.Entities = nil
	msg.Reply = &telegram.Message{ID: 50, From: telegram.User{ID: 100, Bot: true}, Chat: msg.Chat, Thread: 617, Topic: true}
	if out(msg, false) != first {
		t.Fatal("old Hermes reply")
	}
	msg.Reply = nil
	msg.Text = "/status@" + relayName
	if !strings.Contains(out(msg, true), "YOLO") {
		t.Fatal("missing status")
	}
	if checks[-10] != 0 || checks[-11] == 0 {
		t.Fatal("wrong guard")
	}
	msg.Chat.ID = -10
	msg.Text = "same numeric topic"
	second := out(msg, false)
	if second == first || checks[-10] == 0 {
		t.Fatal("collision")
	}
	dm := telegram.Message{Date: 4, Chat: telegram.Chat{ID: 42, Type: "private"}, From: telegram.User{ID: 42}, Text: "hello"}
	if third := out(dm, false); third == first || third == second {
		t.Fatal("DM collision")
	}
}
func TestProtectSharedReply(t *testing.T) {
	for _, secret := range []string{"password = abcdefgh", "12345678:0123456789abcdefghijklmnopqrs", "Bearer abcdefg123456789"} {
		if strings.Contains(sharedBody("content\n"+secret), secret) {
			t.Fatal("shared credential")
		}
	}
	if sharedBody("연구 결과 3건") != "연구 결과 3건" {
		t.Fatal("ordinary answer")
	}
}
