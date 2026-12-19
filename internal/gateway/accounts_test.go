package gateway

import (
	"context"
	"os"
	"path/filepath"
	"rolex/internal/backend"
	"rolex/internal/backend/claude"
	"rolex/internal/continuity"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"testing"
)

// Exercise NewDual down to subprocess stdin/stdout. Fake identity data and
// fake replies only: no user files, HTTP calls, login, or real model usage.
func TestDualStreamBoundary(t *testing.T) {
	root := filepath.Join(t.TempDir(), "dual")
	bin := filepath.Join(t.TempDir(), "fixture")
	ctx := context.Background()
	must(t, os.WriteFile(bin, []byte(`#!/bin/sh
set -eu
name=${HOME##*/}
test "$PWD" = "$HOME/work"
test "$CLAUDE_CONFIG_DIR" = "$HOME/.claude"
if [ "$1" = auth ]; then
 if [ -f "$HOME/changed" ];then name=other;fi
 printf '{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","orgId":"%s","email":"%s@example.invalid","configDirectory":"%s"}\n' "$name" "$name" "$CLAUDE_CONFIG_DIR"
 exit 0
fi
test "$1" = -p
while [ "$#" -gt 2 ];do shift; done
while IFS= read -r msg;do
 printf '{"type":"result","session_id":"%s","is_error":false,"subtype":"success","result":"%s %s"}\n' "$2" "$name" "$1"
done
`), 0700))
	ca, e := claude.Native(root, bin, claude.First, true)
	must(t, e)
	_, e = claude.Native(root, bin, claude.Second, true)
	must(t, e)
	pair, _, e := claude.PairStatus(ctx, root, bin)
	must(t, e)
	in, e := policy().Admit(update(1, "start"))
	must(t, e)
	prof := continuity.Profile{Owner: telegram.Scope{Kind: "dm", Sender: 42, Chat: 42, Bot: policy().Bot}, Groups: map[telegram.Scope]string{in.Scope: "test group"}}
	db := fresh(t, root)
	g, e := NewDual(db, policy, prof, pair, "fixture", nil)
	must(t, e)
	defer func() { g.Close() }()
	check := func(i int64, x, want string) {
		t.Helper()
		input(t, g, update(i, x))
		must(t, g.Work(ctx))
		if !strings.Contains(deliver(t, g, 300+i).Body, want) {
			t.Fatal("wrong subprocess or session mode", i)
		}
	}
	check(1, "first", claude.First+" --session-id")
	check(2, "/job next", claude.Second+" --session-id")
	g.Close()
	db.Close()
	db = fresh(t, root)
	g, e = NewDual(db, policy, prof, pair, "fixture", nil)
	must(t, e)
	must(t, os.WriteFile(filepath.Join(ca.Home, "changed"), nil, 0600))
	check(3, "hold", "계정")
	must(t, os.Remove(filepath.Join(ca.Home, "changed")))
	check(4, "resume", claude.First+" --resume")
}

func TestDualPinAndDrift(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	db := fresh(t, dir)
	ctx := context.Background()
	var opens []store.Turn
	ids := [2]claude.Identity{{Name: claude.First, Fingerprint: "x"}, {Name: claude.Second, Fingerprint: "y"}}
	owner := telegram.Scope{Sender: 42, Bot: policy().Bot}
	cost := map[string]int{claude.First: 80, claude.Second: 10}
	start := func(q Quota) *Engine {
		g := New(db, policy, func(v store.Turn) (session.Stream, error) { opens = append(opens, v); return stub{}, nil })
		g.dual(owner, ids, q)
		return g
	}
	g := start(func(ids [2]claude.Identity) [2]backend.Load {
		var loads [2]backend.Load
		for i, id := range ids {
			loads[i] = backend.Load{Peak: float64(cost[id.Name]), Known: true}
		}
		return loads
	})
	defer func() { g.Close() }()
	run := func(i int64, text string) string {
		input(t, g, update(i, text))
		must(t, g.Work(ctx))
		return deliver(t, g, 1000+i).Body
	}
	run(1, "start")
	cost[claude.First] = 5
	run(2, "same")
	run(3, "/job isolated")
	if len(opens) != 2 || opens[0].Slot != claude.Second || opens[1].Slot != claude.First || opens[1].Job == 0 {
		t.Fatal("allocation mismatch")
	}
	g.Close()
	db.Close()
	db = fresh(t, dir)
	g = start(nil)
	run(4, "restart")
	if len(opens) != 3 || opens[2].Native != opens[0].Native || opens[2].Slot != claude.Second || !opens[2].Resume {
		t.Fatal("lost pin")
	}
	g.Close()
	ids[1].Fingerprint = "z"
	g = start(nil)
	if !strings.Contains(run(5, "different identity"), "계정") || len(opens) != 3 {
		t.Fatal("mismatch not blocked")
	}
	g.Close()
	ids[1].Fingerprint = "y"
	g = start(nil)
	run(6, "restored")
	if len(opens) != 4 || opens[3].Native != opens[0].Native {
		t.Fatal("lost binding after block")
	}
	run(7, "/new")
	run(8, "fresh")
	run(9, "/job new")
	if len(opens) != 6 || opens[4].Slot != claude.Second || opens[5].Slot != claude.First || opens[4].Resume {
		t.Fatal("missing quota fallback")
	}
	other := update(10, "other")
	other.Message.From.ID = 43
	input(t, g, other)
	must(t, g.Work(ctx))
	if len(opens) != 6 {
		t.Fatal("nonowner used private account")
	}
}

func TestClaudeRefreshRefusalRoutesOnlyNextMessage(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "db"))
	ids := [2]claude.Identity{{Name: claude.First, Fingerprint: "1"}, {Name: claude.Second, Fingerprint: "2"}}
	f := &refuse{}
	var opened []store.Turn
	g := New(db, policy, func(v store.Turn) (session.Stream, error) {
		opened = append(opened, v)
		return f, nil
	})
	defer g.Close()
	var cache claude.UsageCache
	g.ClaudeRefused = cache.Refused
	g.yolo = true
	g.dual(telegram.Scope{Sender: 42, Bot: policy().Bot}, ids, cache.Snapshot)
	pin := g.prepare
	g.prepare = func(v *store.Turn) error { v.Backend = "claude"; return pin(v) }
	send := func(seq int64, body string) string {
		input(t, g, update(seq, body))
		must(t, g.Work(context.Background()))
		return deliver(t, g, seq+500).Body
	}
	send(1, "first")
	msg := send(2, "second")
	if f.n != 2 || !strings.Contains(msg, "Claude 1 인증") || !strings.Contains(msg, "rolex_login.sh 1") {
		t.Fatal("unexpected retry or missing guidance", f.n, msg)
	}
	send(3, "third")
	if f.n != 3 || len(opened) != 2 || opened[1].Slot != claude.Second || opened[1].Native != opened[0].Native || !opened[1].Alternate {
		t.Fatal("failed login reused or previous session dropped", f.n, len(opened))
	}
}
