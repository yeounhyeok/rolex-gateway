package gateway

import (
	"context"
	"errors"
	"path/filepath"
	"rolex/internal/backend/agy"
	"rolex/internal/backend/codex"
	"rolex/internal/continuity"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"testing"
)

func TestAgyRouteConversationAndHandoff(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "db"))
	g := New(db, policy, func(store.Turn) (session.Stream, error) { return stub{}, nil })
	defer g.Close()
	g.yolo = true
	g.harness = &harness{}
	g.model = "sonnet"
	must(t, g.EnableRouting(codex.Config{Default: "gpt-test", Models: []string{"gpt-test"}}))
	must(t, g.EnableAgy(agy.Config{Default: "gemini-a", Identity: "fake", Models: []string{"gemini-a", "gemini-b", "claude-opus-5-5-low"}}))
	msg := func(id int64, x string) { input(t, g, update(id, x)) }
	take := func(seq int64, b string) store.Turn {
		v, e := db.Claim(policy())
		must(t, e)
		if v.Seq != seq || v.Backend != b {
			t.Fatal("wrong selection", seq, v.Seq, v.Backend)
		}
		if v.Backend == "" {
			v.Backend = "claude"
		}
		return v
	}
	msg(1, "alpha")
	msg(2, "/backend agy")
	msg(3, "beta")
	msg(4, "/model agy:gemini-b")
	msg(5, "gamma")
	msg(6, "/model agy:nope")
	// A bare Claude-looking id must stay a Claude model, never an agy one.
	msg(7, "/model claude-opus-5-5-low")
	a := take(1, "")
	must(t, db.Finish(a, "alpha-ok", nil, true))
	replies := map[int64]string{}
	for id := int64(1); id <= 5; id++ {
		d, e := db.TakeDelivery()
		must(t, e)
		replies[d.Seq] = d.Body
		must(t, db.CompleteDelivery(d, id, false))
	}
	if !strings.Contains(replies[2], "agy · gemini-a") || !strings.Contains(replies[4], "agy · gemini-b") {
		t.Fatal(replies)
	}
	if !strings.Contains(replies[6], "Antigravity 연결 또는 모델을 확인") {
		t.Fatal(replies[6])
	}
	b := take(3, "agy")
	if b.Model != "gemini-a" {
		t.Fatal(b.Model)
	}
	body, e := db.Handoff(b)
	must(t, e)
	if !strings.Contains(body, "alpha-ok") {
		t.Fatal("no handoff into agy", body)
	}
	if db.PinAgy(&b, "") != store.NoAccount {
		t.Fatal("pinned without identity")
	}
	must(t, db.PinAgy(&b, "fake"))
	if b.Resume || b.Thread != "" || b.Slot != "agy" {
		t.Fatal("new chat must start a new conversation", b.Resume, b.Thread)
	}
	conv := "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	must(t, db.BindAgy(b, conv, ""))
	if !errors.Is(db.BindAgy(b, "11111111-1111-4111-8111-111111111111", ""), store.Stale) {
		t.Fatal("conversation was replaced")
	}
	must(t, db.BindAgy(b, conv, "digest-1"))
	must(t, db.Finish(b, "beta-ok", nil, true))
	c := take(5, "agy")
	if c.Model != "gemini-b" {
		t.Fatal(c.Model)
	}
	must(t, db.PinAgy(&c, "fake"))
	if !c.Resume || c.Thread != conv || c.PromptHash != "digest-1" {
		t.Fatal("lost conversation", c.Resume, c.Thread, c.PromptHash)
	}
	other := c
	other.Thread = ""
	if db.PinAgy(&other, "someone-else") != store.NoAccount {
		t.Fatal("conversation reused under another login")
	}
	body, e = db.Handoff(c)
	must(t, e)
	if body != "" {
		t.Fatal("duplicated handoff", body)
	}
	must(t, db.Finish(c, "gamma-ok", nil, true))
	msg(8, "/new")
	reset := take(8, "")
	if reset.Native != "" {
		t.Fatal("reset")
	}
	msg(9, "/backend agy")
	msg(10, "fresh")
	next := take(10, "agy")
	must(t, db.PinAgy(&next, "fake"))
	if next.Resume || next.Thread != "" || next.Native == b.Native {
		t.Fatal("conversation survived /new")
	}
}

func TestAgyPickerAndStatus(t *testing.T) {
	ctx := context.Background()
	db := fresh(t, filepath.Join(t.TempDir(), "db"))
	g := New(db, policy, nil)
	defer g.Close()
	g.yolo = true
	g.model = "sonnet"
	g.admit = func(s telegram.Scope) bool { return s.Sender == 42 }
	g.harness = &harness{guards: map[int64]func(context.Context) bool{-20: func(context.Context) bool { return true }}}
	must(t, g.EnableRouting(codex.Config{}))
	var n int64
	send := func(q string) store.Delivery {
		n++
		input(t, g, update(n, q))
		return deliver(t, g, 200+n)
	}
	if v := send("/backend"); strings.Contains(v.Body, "agy") {
		t.Fatal("agy offered without a verified CLI", v.Body)
	}
	must(t, g.EnableAgy(agy.Config{Default: "gemini-a", Identity: "fake", Models: []string{"gemini-a", "claude-opus-5-5-low"}}))
	menu := func(cmd string) telegram.Menu {
		d := send(cmd)
		home, e := g.Picker(d.Scope, d.Command, d.Seq, "home")
		must(t, e)
		var button telegram.Button
		for _, row := range home.Keys {
			for _, b := range row {
				if strings.Contains(b.Text, "Antigravity") {
					button = b
				}
			}
		}
		if button.Data == "" {
			t.Fatal("no Antigravity button", home)
		}
		m := *update(n, "").Message
		m.ID = 200 + n
		m.From = telegram.User{ID: 11, Bot: true}
		click := func(b telegram.Button) telegram.Menu {
			n++
			_, out, e := g.Click(ctx, n, &telegram.Callback{ID: "agy", Message: &m, From: telegram.User{ID: 42}, Data: b.Data})
			must(t, e)
			return out
		}
		out := click(button)
		if cmd == "/model" {
			if !strings.Contains(out.Keys[0][1].Text, "claude-opus-5-5-low") {
				t.Fatal(out)
			}
			out = click(out.Keys[0][1])
		}
		return out
	}
	if v := menu("/backend"); !strings.Contains(v.Text, "agy · gemini-a") {
		t.Fatal(v)
	}
	if v := menu("/model"); !strings.Contains(v.Text, "agy · claude-opus-5-5-low") {
		t.Fatal(v)
	}
	if v := send("/status"); !strings.Contains(v.Body, "agy · ") {
		t.Fatal(v)
	}
	if label := answerModelLabel(agy.Name, "gemini-a", ""); label != "Antigravity · gemini-a" {
		t.Fatal(label)
	}
	g.agy = agy.Config{}
	if v := send("/backend agy"); !strings.Contains(v.Body, "유지") {
		t.Fatal(v)
	}
}

func TestAgyWebModeChangesKeepOneProcess(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "db"))
	opens := 0
	p := policy()
	rule := p.Chats[-20]
	rule.Profile = "main"
	p.Chats[-20] = rule
	g := New(db, func() telegram.Policy { return p }, func(v store.Turn) (session.Stream, error) {
		opens++
		return stub{}, db.BindAgy(v, "test-session", "test-digest")
	})
	defer g.Close()
	g.yolo = true
	g.history = &privateHistory{}
	g.prepare = func(v *store.Turn) error { return db.PinAgy(v, "fake") }
	g.model = "sonnet"
	g.admit = func(s telegram.Scope) bool { return s.Sender == 42 }
	g.harness = &harness{lib: &continuity.Library{Hermes: t.TempDir(), Repo: t.TempDir()}, guards: map[int64]func(context.Context) bool{-20: func(context.Context) bool { return true }}}
	must(t, g.EnableRouting(codex.Config{}))
	must(t, g.EnableAgy(agy.Config{Default: "gemini-a", Identity: "fake", Models: []string{"gemini-a"}}))
	input(t, g, update(1, "/backend agy"))
	deliver(t, g, 101)
	for i, local := range []bool{false, true, true, true, false, true} {
		id := int64(i + 2)
		q := "웹 검색"
		if local {
			q = "chat.yeoun.org 상태 점검"
		}
		input(t, g, update(id, q))
		must(t, g.Work(context.Background()))
		d := deliver(t, g, 100+id)
		if strings.Contains(d.Body, "이번 요청은 로컬 자료만") != local {
			t.Fatalf("turn %d missing local guard or leaked it into a web request", i)
		}
	}
	if opens != 1 {
		t.Fatalf("opened %d processes", opens)
	}
}

func TestAgyReasoningMatchesAvailableVariant(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "db"))
	g := New(db, policy, nil)
	defer g.Close()
	g.yolo = true
	g.model = "sonnet"
	g.harness = &harness{}
	must(t, g.EnableRouting(codex.Config{}))
	must(t, g.EnableAgy(agy.Config{Default: "gemini-test-low", Models: []string{"gemini-test-low", "gemini-test-xhigh", "gemini-test-high", "gemini-other-medium"}}))
	input(t, g, update(1, "/backend agy"))
	d := deliver(t, g, 101)
	if strings.Join(g.levels("agy", "gemini-test-low"), ",") != "low,high,xhigh" || g.effectiveEffort("agy", "gemini-test-low", "high") != "low" {
		t.Fatal("incorrect variants")
	}
	input(t, g, update(2, "/reasoning xhigh"))
	deliver(t, g, 102)
	if b, m, e, err := g.selection(d.Scope, false); err != nil || b != "agy" || m != "gemini-test-xhigh" || e != "xhigh" {
		t.Fatal(b, m, e, err)
	}
	input(t, g, update(3, "/reasoning max"))
	deliver(t, g, 103)
	if _, m, e, err := g.selection(d.Scope, false); err != nil || m != "gemini-test-xhigh" || e != "xhigh" {
		t.Fatal(m, e, err)
	}
}

func TestHeliumFirstPageAndDefault(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "db"))
	g := New(db, policy, nil)
	defer g.Close()
	g.yolo = true
	g.model = "claude-sonnet-5-5"
	g.admit = func(s telegram.Scope) bool { return s.Sender == 42 }
	g.harness = &harness{guards: map[int64]func(context.Context) bool{-20: func(context.Context) bool { return true }}}
	must(t, g.EnableRouting(codex.Config{}))
	ids := []string{"gemini-4-neon-high", "gemini-4-neon-medium", "gemini-4-neon-xhigh", "gemini-4-neon-low", "gemini-4-carbon-high", "gemini-4-carbon-medium", "gemini-4-carbon-low", "gemini-helium-high", "gemini-helium-xhigh", "gemini-helium-medium", "gemini-helium-low"}
	must(t, g.EnableAgy(agy.Config{Default: ids[1], Identity: "test", Models: ids}))
	input(t, g, update(1, "/model"))
	d := deliver(t, g, 401)
	menu, e := g.Picker(d.Scope, "/model", d.Seq, "d:agy:0")
	must(t, e)
	if len(menu.Keys) != 3 || menu.Keys[1][0].Text != "Gemini Helium" || !strings.HasSuffix(menu.Keys[1][0].Data, modelToken("agy:gemini-helium")) {
		t.Fatal(menu.Keys)
	}
	for _, row := range menu.Keys {
		for _, b := range row {
			if strings.Contains(b.Text, "high") || strings.Contains(b.Text, "medium") || strings.Contains(b.Text, "low") {
				t.Fatal(b)
			}
		}
	}
	if ids[0] != "gemini-4-neon-high" {
		t.Fatal("mutated CLI catalog")
	}
	m := *update(1, "").Message
	m.ID = 401
	m.From = telegram.User{ID: 11, Bot: true}
	_, _, e = g.Click(context.Background(), 2, &telegram.Callback{ID: "test", Message: &m, From: telegram.User{ID: 42}, Data: menu.Keys[1][0].Data})
	must(t, e)
	if b, m, effort, e := g.selection(d.Scope, true); e != nil || b != "agy" || m != "gemini-helium-high" || effort != "high" {
		t.Fatal(b, m, effort, e)
	}
	input(t, g, update(3, "/reasoning xhigh"))
	d = deliver(t, g, 403)
	if _, m, e, err := g.selection(d.Scope, false); err != nil || m != "gemini-helium-xhigh" || e != "xhigh" {
		t.Fatal(m, e, err)
	}
	if strings.Contains(d.Body, "-xhigh") || !strings.Contains(d.Body, "추론 xhigh") {
		t.Fatal(d.Body)
	}
	input(t, g, update(4, "/model gemini-helium"))
	d = deliver(t, g, 404)
	if _, m, e, err := g.selection(d.Scope, false); err != nil || m != "gemini-helium-xhigh" || e != "xhigh" {
		t.Fatal(m, e, err)
	}
	input(t, g, update(5, "/model agy:gemini-4-carbon"))
	d = deliver(t, g, 405)
	if _, m, e, err := g.selection(d.Scope, false); err != nil || m != "gemini-4-carbon-high" || e != "high" {
		t.Fatal(m, e, err)
	}
	input(t, g, update(6, "/model gemini-helium"))
	deliver(t, g, 406)
	input(t, g, update(7, "/reasoning"))
	d = deliver(t, g, 407)
	menu, e = g.Picker(d.Scope, d.Command, d.Seq, "home")
	must(t, e)
	if len(menu.Keys) != 3 || len(menu.Keys[0]) != 3 || len(menu.Keys[1]) != 1 ||
		menu.Keys[0][0].Text != "low" || menu.Keys[0][1].Text != "medium" ||
		menu.Keys[0][2].Text != "✓ high" || menu.Keys[1][0].Text != "xhigh" {
		t.Fatal(menu.Keys)
	}
	m.ID = 407
	_, reply, e := g.Click(context.Background(), 8, &telegram.Callback{ID: "effort", Message: &m, From: telegram.User{ID: 42}, Data: menu.Keys[0][1].Data})
	must(t, e)
	if _, name, level, err := g.selection(d.Scope, false); err != nil || name != "gemini-helium-medium" || level != "medium" || strings.Contains(reply.Text, "-medium") {
		t.Fatal(name, level, reply.Text, err)
	}
}
