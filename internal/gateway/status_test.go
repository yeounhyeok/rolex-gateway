package gateway

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"rolex/internal/backend/claude"
	"rolex/internal/backend/codex"
	"rolex/internal/store"
	"rolex/internal/telegram"
)

func TestStatusProviderTokens(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "state"))
	p := policy()
	p.Chats[-20].Admins[43] = true
	p.Chats[42] = telegram.Rule{Private: true, Profile: "main", Workspace: "owner", Access: "owner-dm", Users: map[int64]bool{42: true}, Admins: map[int64]bool{42: true}}
	p.Chats[-21] = telegram.Rule{Profile: "main", Workspace: "forum", Access: "forum-owner", Users: map[int64]bool{42: true}, Admins: map[int64]bool{42: true}}
	g := New(db, func() telegram.Policy { return p }, nil)
	defer g.Close()
	g.yolo = true
	g.model = "sonnet"
	g.harness = &harness{guards: map[int64]func(context.Context) bool{-20: func(context.Context) bool { return true }}}
	g.harness.guards[-21] = g.harness.guards[-20]
	must(t, g.EnableRouting(codex.Config{}))
	dm := func(id int64) telegram.Update {
		return telegram.Update{ID: id, Message: &telegram.Message{ID: id + 100, Chat: telegram.Chat{ID: 42, Type: "private"}, From: telegram.User{ID: 42}, Text: "/status"}}
	}
	owner, err := p.Admit(dm(9))
	must(t, err)
	g.history = &privateHistory{}
	g.history.reader.Owner = owner.Scope
	g.usageSummary = func() string { return "PRIVATE QUOTA" }
	in, err := p.Admit(update(1, "fixture"))
	must(t, err)
	_, err = db.Accept(in)
	must(t, err)
	turn, err := db.Claim(p)
	must(t, err)
	turn.Backend = "anthropic-api"
	must(t, db.PinAPI(&turn))
	must(t, db.Finish(turn, "private text", []byte(`{"input_tokens":1000,"cache_creation_input_tokens":30,"cache_read_input_tokens":2000,"output_tokens":4}`), true))
	row, err := db.TakeDelivery()
	must(t, err)
	must(t, db.CompleteDelivery(row, 201, false))
	status := func(u telegram.Update) string {
		input(t, g, u)
		return deliver(t, g, 200+u.ID).Body
	}
	for _, u := range []telegram.Update{update(2, "/status@test_bot"), dm(3)} {
		body := status(u)
		for _, want := range []string{"Claude 구독", "Codex", "Antigravity", "Anthropic API", "24시간", "7일", "3,034", "신규 1,030", "캐시 2,000", "출력 4", "YOLO"} {
			if !strings.Contains(body, want) {
				t.Fatalf("missing %s in %s", want, body)
			}
		}
		if strings.Contains(body, "private text") || strings.Contains(body, "PRIVATE QUOTA") != (u.ID == 3) || strings.Contains(body, "Telegram 전체") != (u.ID == 3) {
			t.Fatal(body)
		}
	}
	other := update(4, "/status")
	other.Message.From.ID = 43
	if body := status(other); strings.Contains(body, "3,034") || !strings.Contains(body, "이 대화") {
		t.Fatal(body)
	}
	if body := status(update(5, "/status 1")); strings.Contains(body, "24시간") || strings.Contains(body, "3,034") {
		t.Fatal(body)
	}
	forum := update(6, "/status")
	forum.Message.Chat.ID = -21
	if body := status(forum); !strings.Contains(body, "3,034") || !strings.Contains(body, "Telegram 전체") {
		t.Fatal(body)
	}
	topic := update(7, "/status")
	topic.Message.Thread = 8
	if body := status(topic); strings.Contains(body, "3,034") || strings.Contains(body, "PRIVATE QUOTA") {
		t.Fatal(body)
	}
}

func TestStatusAccountBreakdown(t *testing.T) {
	report := store.TokenReport{Slots: map[string]store.TokenUsage{
		claude.First:  {Fresh: 2, Cached: 27, Output: 1, Week: 40, Count: 1},
		claude.Second: {Fresh: 1, Output: 4, Week: 7, Count: 1},
		"codex":       {Missing: 1, WeekMissing: 1},
	}, Interrupted: 2, PartialTokens: 17890}
	text := formatTokenStatus(report, true)
	for _, want := range []string{"합계 · 24시간 ≥35 · 7일 ≥47", "Claude 구독 · 24시간 35 · 7일 47", "1번 30 · 2번 5", "캐시 적중률 90.0%", "Codex · 24시간 미계측", "최소 17,890토큰"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %s", want, text)
		}
	}
	if strings.Contains(formatTokenStatus(report, false), "1번") {
		t.Fatal("login breakdown in shared status")
	}
}
