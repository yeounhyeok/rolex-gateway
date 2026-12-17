package gateway

import (
	"context"
	"path/filepath"
	"rolex/internal/backend/claude"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"testing"
)

type refuse struct{ n int }

func (s *refuse) Close() {}
func (s *refuse) Send(ctx context.Context, text string, d func(string)) (claude.Result, error) {
	s.n++
	if s.n == 2 {
		return claude.Result{}, claude.ErrAuthRefresh
	}
	return coreReply(text), nil
}
func coreReply(x string) claude.Result { return claude.Result{Text: x} }
func TestRefusalKeepsPreviousAndAcceptsReply(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "db"))
	var opens []store.Turn
	f := &refuse{}
	g := New(db, policy, func(v store.Turn) (session.Stream, error) { opens = append(opens, v); return f, nil })
	defer g.Close()
	ctx := context.Background()
	input(t, g, update(1, "hello"))
	must(t, g.Work(ctx))
	deliver(t, g, 501)
	input(t, g, update(2, "refuse"))
	must(t, g.Work(ctx))
	if !strings.Contains(deliver(t, g, 502).Body, "인증") {
		t.Fatal("unclassified")
	}
	u := update(3, "retry")
	u.Message.Reply = &telegram.Message{ID: 502, From: telegram.User{ID: 11, Bot: true}, Chat: u.Message.Chat, Topic: true, Thread: 7}
	input(t, g, u)
	must(t, g.Work(ctx))
	if deliver(t, g, 503).Body != "retry" || len(opens) != 2 || !opens[1].Resume || opens[0].Native != opens[1].Native {
		t.Fatal("session lost")
	}
}
