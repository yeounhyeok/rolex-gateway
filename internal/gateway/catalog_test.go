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

func TestModelRefreshLatestAndFixed(t *testing.T) {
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
	if !strings.Contains(reply.Text, "최신") || !strings.Contains(reply.Text, "기본") {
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
	claim(4, newer)
	if !slices.Equal(g.claudeChoices(), []string{"opus", newer, old}) {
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
	for action, want := range map[string]string{"api:0": "claude-api-only", "codex:0": "gpt-b", "agy:0": "gemini-b"} {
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
