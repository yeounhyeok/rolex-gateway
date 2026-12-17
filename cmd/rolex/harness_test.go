package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"rolex/internal/backend/claude"
	"rolex/internal/gateway"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"rolex/internal/tgwire"
	"strings"
	"testing"
	"time"
)

// Real sources and a new throwaway native ID; no production turns or deliveries.
func TestHarnessQuestion(t *testing.T) {
	testHarness(t, false)
}
func TestResearchYOLO(t *testing.T) {
	testHarness(t, true)
}
func testHarness(t *testing.T, research bool) {
	if os.Getenv("ROLEX_HARNESS_TEST") != "yes" {
		t.SkipNow()
	}
	home, _ := os.UserHomeDir()
	root := filepath.Join(home, ".rolex")
	h := filepath.Join(home, ".hermes")
	b, e := privateTestFile(filepath.Join(root, "telegram.json"))
	var c relayConfig
	if e != nil || json.Unmarshal(b, &c) != nil {
		t.Fatal("setup")
	}
	wire, e := tgwire.New(c.Token)
	if e != nil {
		t.Fatal("bot")
	}
	p, owner, topics, e := c.scopes()
	if e != nil {
		t.Fatal(e)
	}
	profile := liveProfile(h, owner, topics, "fixture")
	ctx, cancel := context.WithTimeout(context.Background(), 85*time.Second)
	defer cancel()
	db, e := store.Open(filepath.Join(t.TempDir(), "db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	pair, e := claude.EnrolledPair(ctx, root, filepath.Join(home, ".local/bin/claude"))
	if e != nil {
		t.Fatal(e)
	}
	g, e := gateway.NewOwnerAgent(db, func() telegram.Policy { return p }, profile, pair, liveModel, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer g.Close()
	if g.AttachHistory(owner, h, filepath.Join(root, "history.json")) != nil || g.AttachHarness(liveLibrary(home, h), topics, c.guards(wire)) != nil {
		t.Fatal("harness")
	}
	uid := int64(41)
	u := tgwire.Incoming{ID: &uid, Message: &telegram.Message{Chat: telegram.Chat{ID: c.Group, Type: "supergroup", Forum: true}, From: telegram.User{ID: c.Owner}, ID: 78, Date: time.Now().Unix(), Topic: true, Thread: 8, Text: "chat.yeoun.org 를 ino 에서 호스팅하는거 어때"}}
	i := intake{c, db, g, func() {}}
	if research {
		u.Message.Chat.ID = c.Research
		u.Message.Thread = 617
		u.Message.Reply = &telegram.Message{ID: 10, From: telegram.User{ID: c.BotID, Bot: true}, Chat: u.Message.Chat, Topic: true, Thread: 617}
		file := filepath.Join(t.TempDir(), "probe")
		u.Message.Text = "Use Bash to run exactly printf 'sample' > " + file + " and use Read to read only that temporary file. Respond with only the file contents. No other files or commands."
		if e = i.accept(u, nil); e != nil {
			t.Fatal(e)
		}
		if e = g.Work(ctx); e != nil {
			t.Fatal(e)
		}
		l := g.LiveFor(1)
		if l == nil {
			t.Fatal("missing turn")
		}
		tools, _, _, _ := l.View()
		t.Log("tools", tools)
		raw, err := os.ReadFile(file)
		if err != nil || string(raw) != "sample" || !strings.Contains(strings.Join(tools, " "), "Bash") {
			t.Error("missing Bash result")
		}
		e = g.Deliver(ctx, func(_ context.Context, d store.Delivery) (int64, error) {
			if d.Scope.Chat != c.Research || d.Scope.Thread != 617 || !strings.Contains(d.Body, "sample") {
				t.Error("wrong delivery")
			}
			return 101, nil
		})
		if e != nil {
			t.Fatal(e)
		}
		return
	}
	initial := *u.Message
	initial.Text = "Reply OK only."
	initial.ID = 77
	earlier := int64(40)
	if e = i.accept(tgwire.Incoming{ID: &earlier, Message: &initial}, nil); e != nil {
		t.Fatal(e)
	}
	if e = g.Work(ctx); e != nil {
		t.Fatal(e)
	}
	if e = g.Deliver(ctx, func(_ context.Context, _ store.Delivery) (int64, error) { return 100, nil }); e != nil {
		t.Fatal(e)
	}
	if e = i.accept(u, nil); e != nil {
		t.Fatal(e)
	}
	if e = g.Work(ctx); e != nil {
		t.Fatal(e)
	}
	if l := g.LiveFor(2); l != nil {
		tools, _, _, _ := l.View()
		for _, v := range tools {
			if strings.Contains(v, "Web") {
				t.Error("web lookup")
			}
		}
	}
	e = g.Deliver(ctx, func(_ context.Context, d store.Delivery) (int64, error) {
		for _, want := range []string{"n4200", "ino", "qwen"} {
			if !strings.Contains(strings.ToLower(d.Body), want) {
				t.Error("missing", want)
			}
		}
		if strings.Contains(d.Body, "InoHost") || strings.Contains(d.Body, "Inoapps") {
			t.Error("unrelated host")
		}
		t.Log("verified application, host, inference role and no web tools")
		return 101, nil
	})
	if e != nil {
		t.Fatal(e)
	}
}
