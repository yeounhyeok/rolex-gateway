package gateway

import (
	"context"
	"path/filepath"
	"rolex/internal/backend/agy"
	"rolex/internal/backend/claude"
	"rolex/internal/backend/codex"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"slices"
	"strings"
	"sync"
	"testing"
)

func subscription(id string) claude.Catalog {
	return claude.Catalog{Models: []string{id}, Aliases: map[string]string{"opus": id}, Efforts: map[string][]string{id: {"low", "high"}}}
}

func TestModelRefreshPinnedButtonAndShortcuts(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "models"))
	g := New(db, policy, nil)
	defer g.Close()
	g.yolo = true
	g.model = "claude-sonnet-5-5"
	g.admit = func(s telegram.Scope) bool { return s.Sender == 42 }
	g.harness = &harness{guards: map[int64]func(context.Context) bool{-20: func(context.Context) bool { return true }}}
	must(t, g.EnableRouting(codex.Config{}))
	old, newer := "claude-opus-5-9", "claude-opus-5-10"
	publish := func(id string) {
		g.UpdateModels([2]claude.Catalog{subscription(old), subscription(id)},
			codex.Config{Identity: "user", Default: "gpt-b", Models: []string{"gpt-b"}, Efforts: map[string][]string{"gpt-b": {"low"}}},
			agy.Config{Identity: "home", Default: "gemini-b-high", Models: []string{"gemini-b-high", "gemini-b-low"}},
			claude.API{Models: []string{"claude-api-only"}})
	}
	publish(old)
	input(t, g, update(1, "/model"))
	d := deliver(t, g, 101)
	menu, err := g.ModelMenu(context.Background(), d.Scope, d.Command, d.Seq)
	must(t, err)
	if len(menu.Keys[0]) != 3 {
		t.Fatal("provider missing")
	}
	page, err := g.Picker(d.Scope, d.Command, d.Seq, "d:claude:0")
	must(t, err)
	m := *update(1, "").Message
	m.ID = 101
	m.From = telegram.User{ID: 11, Bot: true}
	q := telegram.Callback{ID: "select", Message: &m, From: telegram.User{ID: 42}, Data: page.Keys[0][0].Data}
	_, reply, err := g.Click(context.Background(), 2, &q)
	must(t, err)
	if strings.Contains(reply.Text, "최신") || !strings.Contains(reply.Text, "Opus 5.9") || !strings.Contains(reply.Text, "기본") {
		t.Fatal(reply.Text)
	}
	claim := func(n int64, want string) {
		t.Helper()
		input(t, g, update(n, "run"))
		v, err := db.ClaimLaneResolved(policy(), store.Any, g.resolveModel)
		must(t, err)
		if v.Model != want || v.Effort != "high" {
			t.Fatal("wrong resolved model", v.Model, v.Effort)
		}
		must(t, db.Finish(v, "ok", nil, true))
	}
	claim(3, old)
	publish(newer)
	claim(4, old)
	if !slices.Equal(g.claudeChoices(), []string{newer, old}) {
		t.Fatal("staggered release", g.claudeChoices())
	}
	input(t, g, update(5, "/model "+old))
	publish("claude-opus-6")
	claim(6, old)
	g.UpdateModels([2]claude.Catalog{}, codex.Config{Identity: "different", Default: "gpt-x", Models: []string{"gpt-x"}}, agy.Config{}, claude.API{})
	if g.resolveModel("claude", "opus") != "claude-opus-6" || g.codex.Default != "gpt-b" || len(g.agy.Models) != 2 || len(g.api.Models) != 1 {
		t.Fatal("bad refresh replaced good data")
	}
	stale, err := g.Picker(d.Scope, d.Command, d.Seq, "home")
	must(t, err)
	if !strings.Contains(stale.Text, "이전 목록") {
		t.Fatal("failed refresh hidden")
	}
	for action, want := range map[string]string{"api:0": "claude-api-only", "codex:0": "GPT-B", "agy:0": "Gemini B"} {
		page, err := g.Picker(d.Scope, d.Command, d.Seq, action)
		must(t, err)
		if page.Keys[0][0].Text != want || len(page.Keys[0]) != 1 {
			t.Fatal(action, page.Keys)
		}
	}
	input(t, g, update(7, "/model gpt-b"))
	v, e := db.Selection(d.Scope, false)
	must(t, e)
	if v.Backend != "codex" || v.Model != "gpt-b" {
		t.Fatal(v)
	}
	input(t, g, update(8, "/model gemini-b"))
	v, e = db.Selection(d.Scope, false)
	must(t, e)
	if v.Backend != "agy" || v.Model != "gemini-b-high" {
		t.Fatal(v)
	}
}

func TestModelRefreshConcurrency(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "models"))
	g := New(db, policy, nil)
	defer g.Close()
	g.yolo = true
	g.harness = &harness{}
	must(t, g.EnableRouting(codex.Config{Identity: "same", Models: []string{"gpt-0"}, Default: "gpt-0"}))
	in, err := policy().Admit(update(1, "/model"))
	must(t, err)
	v := store.Turn{Scope: in.Scope, Seq: 12}
	g.active[lane{in.Scope, 0}] = run{models: g.modelCatalog, seq: v.Seq, cancel: func() {}}
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := 0; i < 40; i++ {
			g.UpdateModels([2]claude.Catalog{subscription("claude-opus-7")}, codex.Config{Identity: "same", Models: []string{"gpt-1"}, Default: "gpt-1"}, agy.Config{}, claude.API{})
		}
	})
	for i := 0; i < 40; i++ {
		if _, err := g.Picker(in.Scope, "/model", 1, "codex:0"); err != nil {
			t.Fatal(err)
		}
		if g.turnModels(v).codex.Default != "gpt-0" {
			t.Fatal("running turn changed")
		}
	}
	wg.Wait()
	if g.codex.Default != "gpt-1" {
		t.Fatal("new generation not installed")
	}
}

func TestFullModelNamesAfterRefresh(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "names"))
	g := New(db, policy, nil)
	defer g.Close()
	g.yolo = true
	g.model = "claude-sonnet-5-5"
	g.harness = &harness{guards: map[int64]func(context.Context) bool{-20: func(context.Context) bool { return true }}}
	must(t, g.EnableRouting(codex.Config{}))
	const gpt = "gpt-6.3-astra"
	publish := func(id string) {
		g.UpdateModels([2]claude.Catalog{subscription(id), subscription(id)},
			codex.Config{Identity: "test", Default: gpt, Models: []string{gpt}},
			agy.Config{}, claude.API{})
	}
	publish("claude-opus-5-5")
	input(t, g, update(1, "/default opus"))
	d := deliver(t, g, 101)
	if !strings.Contains(d.Body, "Opus 5.5") || strings.Contains(d.Body, "최신") {
		t.Errorf("default confirmation: %s", d.Body)
	}
	publish("claude-opus-5-6")
	for _, cmd := range []string{"/model", "/default", "/reasoning", "/backend"} {
		home, err := g.Picker(d.Scope, cmd, 2, "home")
		must(t, err)
		if !strings.Contains(home.Text, "Opus 5.6") || strings.Contains(home.Text, "최신") {
			t.Errorf("home %s: %s", cmd, home.Text)
		}
	}
	for _, x := range []struct{ page, label, id string }{
		{"claude:0", "✓ Opus 5.6", "claude-opus-5-6"},
		{"d:claude:0", "✓ Opus 5.6", "claude-opus-5-6"},
		{"codex:0", "GPT-6.3-Astra", gpt},
	} {
		page, err := g.Picker(d.Scope, "/model", 2, x.page)
		must(t, err)
		if len(page.Keys) != 2 || len(page.Keys[0]) != 1 || page.Keys[0][0].Text != x.label || !strings.HasSuffix(page.Keys[0][0].Data, modelToken(x.id)) || strings.Contains(page.Text, "최신") {
			t.Errorf("%s: %v", x.page, page)
		}
	}
	input(t, g, update(2, "/model GPT-6.3-Astra"))
	d = deliver(t, g, 102)
	if !strings.Contains(d.Body, "GPT-6.3-Astra") {
		t.Errorf("Codex: %s", d.Body)
	}
	v, err := db.Selection(d.Scope, false)
	must(t, err)
	if v.Model != gpt || v.Backend != "codex" {
		t.Fatal(v)
	}
	input(t, g, update(3, "/model default"))
	deliver(t, g, 103)
	input(t, g, update(4, "/reasoning low"))
	deliver(t, g, 104)
	input(t, g, update(5, "/model claude-opus-5-6"))
	deliver(t, g, 105)
	publish("claude-opus-5-7")
	v, err = db.Selection(d.Scope, false)
	must(t, err)
	if v.Model != "claude-opus-5-6" || v.Effort != "low" {
		t.Fatal("lost explicit version or effort", v)
	}
	home, err := g.Picker(d.Scope, "/model", 6, "home")
	must(t, err)
	if !strings.Contains(home.Text, "현재 claude · Opus 5.6") || !strings.Contains(home.Text, "내 기본값 claude · Opus 5.7") {
		t.Error(home.Text)
	}
}
