package gateway

import (
	"context"
	"strings"
	"testing"
	"time"

	"rolex/internal/backend"
	"rolex/internal/backend/codex"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"rolex/internal/tgwire"
)

func TestQuotaMenuRemainingAndResets(t *testing.T) {
	now := time.Date(2026, 12, 19, 9, 1, 0, 0, time.UTC)
	q := backend.QuotaWindows{FiveHour: backend.Remaining(0, now.Add(time.Hour)), Week: backend.Remaining(26, now.Add(25*time.Hour)), Observed: now}
	r := backend.QuotaReport{Codex: q, Gemini: backend.QuotaWindows{FiveHour: backend.Remaining(100, time.Time{}), Week: backend.Remaining(99.16, time.Time{})}}
	plain := renderQuota(r, now, 47, false)
	for _, part := range []string{"Claude 1", "Claude 2", "Codex", "Gemini", "Claude / GPT", "**0%**", "**26%**", "**100%**", "**99.2%**", "19:01 초기화", "⚪ 미확인"} {
		if !strings.Contains(plain.Text, part) {
			t.Fatalf("%q missing in %s", part, plain.Text)
		}
	}
	html := tgwire.Rich(plain.Text)
	if len([]rune(plain.Text)) > 400 || !strings.Contains(html, "<b>0%</b>") || strings.Contains(html, "**") || strings.Contains(html, "토큰") {
		t.Fatal(html)
	}
	t.Log(html)
	reset := renderQuota(r, now, 47, true)
	if !strings.Contains(reset.Text, "12/20 19:01") || strings.Contains(reset.Text, "%") || !strings.Contains(reset.Text, "미제공") {
		t.Fatal(reset)
	}
	if plain.Keys[0][1].Data != "rx:47:resets" || reset.Keys[0][1].Data != "rx:47:quota" {
		t.Fatal(plain.Keys)
	}
	if !strings.Contains(quotaValue(backend.Remaining(0.01, time.Time{}), now, false), "<0.1%") || quotaValue(q.FiveHour, now.Add(time.Hour), false) != "⚪ 미확인" {
		t.Fatal("rounding or expiry")
	}
}

func TestQuotaMenuAuthorization(t *testing.T) {
	db := fresh(t, t.TempDir()+"/db")
	p := policy()
	p.Chats[42] = telegram.Rule{Private: true, Profile: "main", Workspace: "owner", Access: "owner-dm", Users: map[int64]bool{42: true}, Admins: map[int64]bool{42: true}}
	p.Chats[-21] = telegram.Rule{Profile: "main", Workspace: "forum", Access: "forum-owner", Users: map[int64]bool{42: true}, Admins: map[int64]bool{42: true}}
	g := New(db, func() telegram.Policy { return p }, nil)
	defer g.Close()
	g.admit = func(s telegram.Scope) bool { return s.Sender == 42 }
	g.harness = &harness{guards: map[int64]func(context.Context) bool{-20: func(context.Context) bool { return true }, -21: func(context.Context) bool { return true }}}
	g.yolo = true
	g.model = "sonnet"
	must(t, g.EnableRouting(codex.Config{}))
	dm := telegram.Update{ID: 1, Message: &telegram.Message{ID: 101, Chat: telegram.Chat{ID: 42, Type: "private"}, From: telegram.User{ID: 42}, Text: "/status"}}
	owner, err := p.Admit(dm)
	must(t, err)
	g.history = &privateHistory{}
	g.history.reader.Owner = owner.Scope
	calls := 0
	g.Limits = func(context.Context) backend.QuotaReport { calls++; return backend.QuotaReport{} }
	ctx := context.Background()
	forum := update(2, "/status@test_bot")
	forum.Message.Chat.ID = -21
	for _, u := range []telegram.Update{dm, forum} {
		input(t, g, u)
		d := deliver(t, g, u.ID+200)
		if d.Body != store.QuotaPending || d.Job != 0 || d.Picker {
			t.Fatal(d)
		}
		menu, e := g.QuotaMenu(ctx, d.Scope, d.Seq, false)
		must(t, e)
		m := *u.Message
		m.ID = u.ID + 200
		m.From = telegram.User{ID: 11, Bot: true}
		cb := &telegram.Callback{ID: "test", From: telegram.User{ID: 42}, Message: &m, Data: menu.Keys[0][1].Data}
		_, next, e := g.Click(ctx, 12, cb)
		must(t, e)
		if !next.ResetTimes || next.QuotaSeq != d.Seq {
			t.Fatal(next)
		}
		cb.Data = menu.Keys[0][0].Data
		_, next, e = g.Click(ctx, 13, cb)
		must(t, e)
		if next.ResetTimes || next.QuotaSeq != d.Seq {
			t.Fatal(next)
		}
		cb.From.ID = 43
		if _, _, e = g.Click(ctx, 14, cb); e == nil {
			t.Fatal("wrong caller")
		}
		cb.From.ID = 42
		m.ID++
		if _, _, e = g.Click(ctx, 15, cb); e == nil {
			t.Fatal("wrong message")
		}
	}
	input(t, g, update(3, "/status"))
	shared := deliver(t, g, 203)
	if shared.Body != store.QuotaPrivate {
		t.Fatal(shared)
	}
	if _, err := g.QuotaMenu(ctx, shared.Scope, 3, false); err == nil || calls != 2 {
		t.Fatal("unexpected account access")
	}
	input(t, g, update(4, "/status 3"))
	if d := deliver(t, g, 204); d.Body == store.QuotaPending || d.Body == store.QuotaPrivate {
		t.Fatal("numbered job intercepted")
	}
}
