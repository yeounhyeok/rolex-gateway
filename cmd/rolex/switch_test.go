package main

import (
	"context"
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
	"time"
)

// Real providers, synthetic topic, no Telegram calls or production database writes.
func TestLiveSwitch(t *testing.T) {
	if os.Getenv("ROLEX_SWITCH_TEST") != "yes" {
		t.SkipNow()
	}
	h, _ := os.UserHomeDir()
	root := filepath.Join(h, ".rolex")
	temp := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	cfg := relayConfig{Owner: 42, Group: -10, Research: -11, BotID: 100, Since: 1, Topics: []int64{1}}
	p, owner, topics, e := cfg.scopes()
	if e != nil {
		t.Fatal(e)
	}
	pair, e := claude.EnrolledPair(ctx, root, filepath.Join(h, ".local/bin/claude"))
	if e != nil {
		t.Fatal(e)
	}
	cx := installedCodex(ctx, h, temp)
	if len(cx.Models) == 0 {
		t.Fatal("app-server probe failed")
	}
	ok := func(context.Context) bool { return true }
	var uid int64
	for n, round := range [][][2]string{
		{{"Remember the word apricot. Reply only apricot. No tools.", "apricot"}, {"/backend codex", "codex"}, {"Which word did I just ask you to remember? Reply only that word. No tools.", "apricot"}},
		{{"/status", "codex"}, {"New word tulip. Remember it. Reply only tulip. No tools.", "tulip"}, {"/backend claude", "claude"}, {"Reply only with the new word from the last exchange, no tools.", "tulip"}},
	} {
		func() {
			db, e := store.Open(filepath.Join(temp, "testdb"))
			if e != nil {
				t.Fatal(e)
			}
			defer db.Close()
			g, e := gateway.NewOwnerAgent(db, func() telegram.Policy { return p }, liveProfile(temp, owner, topics, "fixture"), pair, liveModel, nil)
			if e != nil {
				t.Fatal(e)
			}
			defer g.Close()
			if g.AttachHistory(owner, temp, filepath.Join(temp, "manifest")) != nil || g.AttachHarness(&continuity.Library{}, topics, map[int64]func(context.Context) bool{-10: ok, -11: ok}) != nil || g.EnableRouting(cx) != nil {
				t.Fatal("harness")
			}
			i := intake{cfg, db, g, func() {}}
			for _, step := range round {
				uid++
				m := telegram.Message{ID: uid, Date: time.Now().Unix(), From: telegram.User{ID: 42}, Chat: telegram.Chat{ID: -10, Type: "supergroup", Forum: true}, Topic: true, Thread: 8, Text: step[0]}
				if e = i.accept(tgwire.Incoming{ID: &uid, Message: &m}, nil); e != nil {
					t.Fatal(e)
				}
				if !strings.HasPrefix(step[0], "/") {
					if e = g.Work(ctx); e != nil {
						t.Fatal(uid, e)
					}
				}
				if e = g.Deliver(ctx, func(_ context.Context, d store.Delivery) (int64, error) {
					if d.Scope.Thread != 8 || !strings.Contains(strings.ToLower(d.Body), step[1]) {
						t.Fatal("wrong result", n, uid)
					}
					return uid + 200, nil
				}); e != nil {
					t.Fatal(uid, e)
				}
				t.Log("verified", uid)
			}
		}()
	}
}
