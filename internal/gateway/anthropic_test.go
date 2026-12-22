package gateway

import (
	"context"
	"path/filepath"
	"rolex/internal/backend"
	"rolex/internal/backend/claude"
	"rolex/internal/backend/codex"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"testing"
)

func TestAnthropicPickerAndIsolation(t *testing.T) {
	ctx := context.Background()
	db := fresh(t, filepath.Join(t.TempDir(), "db"))
	g := New(db, policy, nil)
	defer g.Close()
	g.yolo = true
	g.model = "sonnet"
	g.admit = func(s telegram.Scope) bool { return s.Sender == 42 }
	g.harness = &harness{guards: map[int64]func(context.Context) bool{-20: func(context.Context) bool { return true }}}
	g.AttachAnthropic(claude.API{Models: []string{claude.APIDefault, "claude-haiku-5-5"}})
	must(t, g.EnableRouting(codex.Config{}))
	var n int64
	send := func(q string) store.Delivery {
		n++
		input(t, g, update(n, q))
		return deliver(t, g, 200+n)
	}
	menu := func(cmd string) telegram.Menu {
		d := send(cmd)
		home, e := g.Picker(d.Scope, d.Command, d.Seq, "home")
		must(t, e)
		if !strings.Contains(home.Keys[1][0].Text, "별도 과금") {
			t.Fatal(home)
		}
		m := *update(n, "").Message
		m.ID = 200 + n
		m.From = telegram.User{ID: 11, Bot: true}
		click := func(b telegram.Button) telegram.Menu {
			n++
			_, out, e := g.Click(ctx, n, &telegram.Callback{ID: "api", Message: &m, From: telegram.User{ID: 42}, Data: b.Data})
			must(t, e)
			return out
		}
		out := click(home.Keys[1][0])
		if cmd == "/model" {
			if out.Keys[0][0].Data == home.Keys[0][0].Data || strings.HasSuffix(out.Keys[0][0].Data, modelToken(claude.APIDefault)) {
				t.Fatal("subscription and API buttons collide")
			}
			out = click(out.Keys[0][1])
		}
		return out
	}
	if v := menu("/backend"); !strings.Contains(v.Text, "Sonnet 5.5") || !strings.Contains(v.Text, "별도 과금") {
		t.Fatal(v)
	}
	if v := menu("/model"); !strings.Contains(v.Text, "Haiku 5.5") {
		t.Fatal(v)
	}
	if v := send("/status"); !strings.Contains(v.Body, claude.APIName) {
		t.Fatal(v)
	}
	if v := send("/model api:unknown"); !strings.Contains(v.Body, "유지") {
		t.Fatal(v)
	}
	if v := send("/model claude-sonnet-5-5"); !strings.Contains(v.Body, "claude · Sonnet 5.5") {
		t.Fatal(v)
	}
	if v := send("/backend anthropic-api"); !strings.Contains(v.Body, "Haiku 5.5") {
		t.Fatal(v)
	}
	if label := g.answerModelLabel(claude.APIName, claude.APIDefault, ""); label != "Anthropic API · Sonnet 5.5" {
		t.Fatal(label)
	}
	g.api = claude.API{}
	if v := send("/backend api"); !strings.Contains(v.Body, "유지") {
		t.Fatal(v)
	}
}

func TestBalanceAndProviderHistory(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "db"))
	var turns []store.Turn
	g := New(db, policy, func(v store.Turn) (session.Stream, error) { turns = append(turns, v); return stub{}, nil })
	defer g.Close()
	g.yolo = true
	g.model = "sonnet"
	g.history = &privateHistory{}
	g.harness = &harness{guards: map[int64]func(context.Context) bool{-20: func(context.Context) bool { return true }}}
	must(t, g.EnableRouting(codex.Config{}))
	g.AttachAnthropic(claude.API{Models: []string{claude.APIDefault}})
	ids := [2]claude.Identity{{Name: "A", Fingerprint: "a"}, {Name: "B", Fingerprint: "b"}}
	usage := map[string]int{"A": 9, "B": 5}
	var cacheKeys []string
	g.prepare = func(v *store.Turn) error {
		cacheKeys = append(cacheKeys, v.SourceKey("skill:test"))
		return nil
	}
	g.dual(telegram.Scope{Sender: 42, Bot: policy().Bot}, ids, func(ids [2]claude.Identity) [2]backend.Load {
		var loads [2]backend.Load
		for i, id := range ids {
			loads[i] = backend.Load{Peak: float64(usage[id.Name]), Known: true}
		}
		return loads
	})
	run := func(n int64, q string) store.Delivery {
		input(t, g, update(n, q))
		if !strings.HasPrefix(q, "/backend") {
			must(t, g.Work(context.Background()))
		}
		d := deliver(t, g, 100+n)
		if d.Seq != n {
			t.Fatal("wrong delivery", d)
		}
		return d
	}
	run(1, "first")
	usage["B"] = 11
	run(2, "second")
	if len(turns) != 1 || turns[0].Slot != "B" {
		t.Fatal("warm session lost")
	}
	usage["B"] = 40
	run(3, "third")
	if len(cacheKeys) != 3 || cacheKeys[0] != cacheKeys[1] || cacheKeys[2] == cacheKeys[1] {
		t.Fatal("wrong login for skill cache", cacheKeys)
	}
	if len(turns) != 2 || turns[1].Slot != "A" || turns[1].Resume || !strings.Contains(turns[1].Text, "second") {
		t.Fatal("missing login handoff", turns)
	}
	run(4, "/backend api")
	run(5, "api")
	if len(turns) != 3 || turns[2].Slot != claude.APIName || turns[2].Resume || !strings.Contains(turns[2].Text, "third") {
		t.Fatal("API history", turns)
	}
	g.pool.DiscardIdle()
	run(6, "/backend claude")
	usage["A"] = 100
	run(7, "back")
	if len(turns) != 4 || turns[3].Slot != "B" || !turns[3].Resume {
		t.Fatal("failed to return to B")
	}
	run(8, "/backend api")
	run(9, "again")
	if len(turns) != 5 || turns[4].Slot != claude.APIName || !turns[4].Resume {
		t.Fatal("failed to resume API")
	}
	run(10, "/backend claude")
	usage["B"] = 100
	d := run(11, "capped")
	if len(turns) != 5 || !strings.Contains(d.Body, "계정") {
		t.Fatal("paid fallback")
	}
	run(12, "/backend api")
	dNew := run(13, "/new")
	if b, _, _, err := g.selection(dNew.Scope, false); err != nil || b != "claude" {
		t.Fatal("expected /new to reset api route back to default, got", b, err)
	}
	run(14, "/backend api")
	run(15, "new api")
	if turns[len(turns)-1].Resume || turns[len(turns)-1].Slot != claude.APIName {
		t.Fatal("API after reset")
	}
}
