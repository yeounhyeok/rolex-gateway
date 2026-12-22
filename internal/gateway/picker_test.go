package gateway

import (
	"context"
	"database/sql"
	"path/filepath"
	"rolex/internal/backend/claude"
	"rolex/internal/backend/codex"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"testing"
)

func TestInlineSelection(t *testing.T) {
	ctx := context.Background()
	db := fresh(t, filepath.Join(t.TempDir(), "picker"))
	g := New(db, policy, nil)
	defer g.Close()
	g.yolo = true
	g.model = "sonnet"
	g.admit = func(s telegram.Scope) bool { return s.Sender == 42 }
	g.harness = &harness{guards: map[int64]func(context.Context) bool{-20: func(context.Context) bool { return true }}}
	must(t, g.EnableRouting(codex.Config{Default: "gpt-a", Models: []string{"gpt-a", "gpt-b", "gpt-c", "gpt-d", "gpt-e", "gpt-f", "gpt-g", "gpt-h", "gpt-nine"}}))
	g.subscriptions[0] = claude.Catalog{
		Models:  []string{"claude-sonnet-5-5", "claude-opus-5-5", "claude-haiku-5-5", "claude-fable-5-2"},
		Aliases: map[string]string{"sonnet": "claude-sonnet-5-5", "opus": "claude-opus-5-5", "haiku": "claude-haiku-5-5", "fable": "claude-fable-5-2"},
	}
	input(t, g, update(1, "/model"))
	d := deliver(t, g, 401)
	if !d.Picker {
		t.Fatal("missing picker")
	}
	root, e := g.Picker(d.Scope, d.Command, d.Seq, "home")
	must(t, e)
	m := *update(1, "").Message
	m.ID = 401
	m.From = telegram.User{ID: 11, Bot: true}
	q := telegram.Callback{ID: "test", Message: &m, From: telegram.User{ID: 42}, Data: root.Keys[0][1].Data}
	deny := func() {
		t.Helper()
		if _, _, e := g.Click(ctx, 2, &q); e != telegram.Denied {
			t.Fatal("forged or expired callback", e)
		}
	}
	q.From.ID = 43
	deny()
	q.From.ID = 42
	m.Thread = 8
	deny()
	m.Thread = 7
	m.ID = 402
	deny()
	m.ID = 401
	m.From.Bot = false
	deny()
	m.From.Bot = true
	click := func(uid int64, b telegram.Button) telegram.Menu {
		t.Helper()
		if len(b.Data) > 64 {
			t.Fatal("too long")
		}
		q.Data = b.Data
		scope, menu, e := g.Click(ctx, uid, &q)
		must(t, e)
		if scope != d.Scope {
			t.Fatal("wrong destination")
		}
		return menu
	}
	first := click(3, root.Keys[0][1])
	if len(first.Keys) != 6 {
		t.Fatal("page one")
	}
	next := click(4, first.Keys[4][0])
	if next.Keys[0][0].Text != "GPT-Nine" {
		t.Fatal("next")
	}
	prev := click(5, next.Keys[1][0])
	home := click(6, prev.Keys[5][0])
	if home.Keys[0][0].Text != "✓ Claude" {
		t.Fatal("back")
	}
	last := click(7, next.Keys[0][0])
	if len(last.Keys) > 0 || !strings.Contains(last.Text, "GPT-Nine") {
		t.Fatal("selection")
	}
	deny()
	if _, e := db.TakeDelivery(); e != sql.ErrNoRows {
		t.Fatal("duplicate reply")
	}
	b, v, e := db.Route(d.Scope, "")
	must(t, e)
	if b != "codex" || v != "gpt-nine" {
		t.Fatal("route")
	}
	input(t, g, update(8, "/backend"))
	d = deliver(t, g, 403)
	m.ID = 403
	home, e = g.Picker(d.Scope, d.Command, d.Seq, "home")
	must(t, e)
	if menu := click(9, home.Keys[1][0]); !strings.Contains(menu.Text, "닫았") {
		t.Fatal("cancel")
	}
	deny()
	_, v, e = db.Route(d.Scope, "")
	must(t, e)
	if v != "gpt-nine" {
		t.Fatal("cancel changed model")
	}
	input(t, g, update(10, "/backend"))
	d = deliver(t, g, 404)
	m.ID = 404
	home, e = g.Picker(d.Scope, d.Command, d.Seq, "home")
	must(t, e)
	click(11, home.Keys[0][0])
	b, v, e = db.Route(d.Scope, "")
	must(t, e)
	if b != "claude" || v != "sonnet" {
		t.Fatal("return to claude")
	}
	input(t, g, update(12, "/model opus"))
	if d = deliver(t, g, 405); d.Picker {
		t.Fatal("text selection rendered as menu")
	}
	input(t, g, update(13, "/model"))
	d = deliver(t, g, 406)
	m.ID = 406
	claudeMenu, e := g.Picker(d.Scope, d.Command, d.Seq, "claude:0")
	must(t, e)
	for i, label := range []string{"Sonnet 5.5", "✓ Opus 5.5", "Haiku 5.5", "Fable 5.2"} {
		if claudeMenu.Keys[i/2][i%2].Text != label {
			t.Fatal(claudeMenu.Keys)
		}
	}
	if len(claudeMenu.Keys) != 3 || strings.Contains(claudeMenu.Text, "최신") {
		t.Fatal("duplicate alias rows", claudeMenu)
	}
	q.Data = PickerPrefix + "13:" + modelToken("opus")
	deny()
	q.Data = PickerPrefix + "13:" + modelToken("claude-unknown-70")
	deny()
	click(14, claudeMenu.Keys[0][0])
	b, v, e = db.Route(d.Scope, "")
	must(t, e)
	if b != "claude" || v != "claude-sonnet-5-5" {
		t.Fatal(b, v)
	}
}
func TestUncertainThenQuestion(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "p"))
	g := New(db, policy, nil)
	defer g.Close()
	send := func(i int64, x string) { input(t, g, update(i, x)) }
	take := func() store.Turn { v, e := db.Claim(policy()); must(t, e); return v }
	send(1, "please check the picker")
	v := take()
	must(t, db.Finish(v, "previous answer", nil, true))
	deliver(t, g, 20)
	send(2, "find the files")
	v = take()
	must(t, db.Finish(v, "", nil, false))
	deliver(t, g, 21)
	send(3, "?")
	if d := deliver(t, g, 22); d.Command != "/status" || !strings.Contains(d.Body, "#2") {
		t.Fatal(d)
	}
	if _, e := db.Claim(policy()); e != sql.ErrNoRows {
		t.Fatal("question mark sent to CLI")
	}
	send(4, "what happened?")
	a := take()
	h, e := db.InterruptedContext(a)
	must(t, e)
	if a.Native == v.Native || a.Resume || !strings.Contains(h, "previous answer") || !strings.Contains(h, "find the files") {
		t.Fatal("lost context or reused uncertain thread")
	}
	a.Scope.Thread++
	if h, e = db.InterruptedContext(a); h != "" || e != nil {
		t.Fatal("topic leak")
	}
	a.Scope.Thread--
	must(t, db.Finish(a, "", nil, false))
	deliver(t, g, 25)
	send(5, "/new")
	take()
	deliver(t, g, 26)
	send(6, "new")
	if h, e = db.InterruptedContext(take()); h != "" || e != nil {
		t.Fatal("crossed /new")
	}
}
