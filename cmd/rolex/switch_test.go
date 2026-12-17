package main

import (
	"context"
	"database/sql"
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

// Synthetic people and bots, real providers, temporary state. Never send to Telegram.
func TestPeerNative(t *testing.T) {
	history := os.Getenv("ROLEX_TOPIC_TEST") == "yes"
	if !history && os.Getenv("ROLEX_PEER_TEST") != "yes" {
		t.SkipNow()
	}
	h, _ := os.UserHomeDir()
	temp := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	cfg := relayConfig{Owner: 42, Group: -10, Research: -11, BotID: 100, Since: 1, Topics: []int64{1}, ResearchMembers: map[int64]bool{44: false, 45: true}}
	p, owner, topics, e := cfg.scopes()
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	check(e)
	pair, e := claude.EnrolledPair(ctx, filepath.Join(h, ".rolex"), filepath.Join(h, ".local/bin/claude"))
	check(e)
	cx := installedCodex(ctx, h, temp)
	if len(cx.Models) == 0 {
		t.Fatal("Codex unavailable")
	}
	db, e := store.Open(filepath.Join(temp, "db"))
	check(e)
	defer db.Close()
	g, e := gateway.NewOwnerAgent(db, func() telegram.Policy { return p }, liveProfile(temp, owner, topics, "ROLEX test"), pair, liveModel, nil)
	check(e)
	defer g.Close()
	g.PeerActive = func(_ context.Context, s telegram.Scope) bool { return p.Peer(s) }
	ok := func(context.Context) bool { return true }
	check(g.AttachHistory(owner, temp, filepath.Join(temp, "manifest")))
	check(g.AttachHarness(&continuity.Library{Notes: &continuity.Notebook{Vault: temp + "/empty"}}, topics, map[int64]func(context.Context) bool{-10: ok, -11: ok}))
	check(g.EnableRouting(cx))
	i := intake{cfg, db, g, func() {}}
	var uid int64
	if history {
		for _, line := range []struct {
			sender telegram.User
			text   string
			thread int64
		}{
			{telegram.User{ID: 44, FirstName: "Alice"}, "My fruit is persimmon.", 617},
			{telegram.User{ID: 45, FirstName: "LabBot", Bot: true}, "My color is saffron.", 617},
			{telegram.User{ID: 45, FirstName: "LabBot", Bot: true}, "My color is blue.", 618},
		} {
			uid++
			msg := telegram.Message{ID: uid + 100, Date: time.Now().Unix(), Chat: telegram.Chat{ID: -11, Type: "supergroup", Forum: true}, Topic: true, Thread: line.thread, From: line.sender, Text: line.text}
			check(i.accept(tgwire.Incoming{ID: &uid, Message: &msg}, nil))
			if seen, e := db.Seen(p.Bot, uid); e != nil || seen {
				t.Fatal("passive message routed")
			}
		}
	}
	for _, actor := range []telegram.User{{ID: 44}, {ID: 45, Bot: true}} {
		chat := telegram.Chat{ID: -11, Type: "supergroup", Forum: true}
		msg := telegram.Message{Chat: chat, Topic: true, Thread: 617, From: actor, Reply: &telegram.Message{ID: 70, Chat: chat, Topic: true, Thread: 617, From: telegram.User{ID: 100, Bot: true}}}
		send := func(text, want string, command bool) {
			t.Helper()
			uid++
			msg.ID = uid + 100
			msg.Date = time.Now().Unix()
			msg.Text = text
			check(i.accept(tgwire.Incoming{ID: &uid, Message: &msg}, nil))
			if !command {
				check(g.Work(ctx))
			}
			delivered := false
			check(g.Deliver(ctx, func(_ context.Context, d store.Delivery) (int64, error) {
				if d.Scope.Sender != actor.ID || !p.Peer(d.Scope) || !strings.Contains(strings.ToLower(d.Body), want) {
					t.Fatal("unexpected reply", uid)
				}
				delivered = true
				return uid + 200, nil
			}))
			if !delivered {
				t.Fatal("missing reply", uid)
			}
		}
		if !actor.Bot {
			send("/backend@"+relayName+" codex", "codex", true)
		}
		if history {
			msg.Reply = nil
			tag := "@" + relayName
			if actor.Bot {
				tag = "ROLEX"
				msg.Entities = []telegram.Entity{{Type: "text_mention", Length: 5, User: &telegram.User{ID: 100, Bot: true}}}
			}
			send(tag+" From this topic only, what fruit did Alice mention, and what color did LabBot name? Reply only in English as fruit-color with a hyphen. No tools.", "persimmon-saffron", false)
			t.Log("verified same-topic human and bot quotes via mention, bot", actor.Bot)
			metrics, e := sql.Open("sqlite", "file:"+filepath.Join(temp, "db", "rolex.db")+"?mode=ro")
			check(e)
			defer metrics.Close()
			var raw string
			check(metrics.QueryRow("SELECT stats FROM usage JOIN inbox USING(seq) WHERE uid=?", uid).Scan(&raw))
			var usage struct {
				store.NativeUsage
				Total struct {
					Input  int `json:"inputTokens"`
					Cached int `json:"cachedInputTokens"`
				}
			}
			check(json.Unmarshal([]byte(raw), &usage))
			t.Logf("synthetic request fresh input=%d", usage.Input+usage.Write+int64(usage.Total.Input-usage.Total.Cached))
			continue
		}
		file := filepath.Join(t.TempDir(), "probe")
		send("Use the shell to run exactly printf 'sample' > "+file+" and then read only that temporary file. Respond with only the file contents. No other files or commands.", "sample", false)
		b, e := os.ReadFile(file)
		check(e)
		if string(b) != "sample" {
			t.Fatal("probe content")
		}
		t.Log("verified temporary shell file and delivery, bot", actor.Bot)
	}
}
