package gateway

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"testing"
	"time"
)

func TestReservedResearchWhileChatBusy(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "db"))
	p := policy()
	r := p.Chats[-20]
	r.Access = "research-owner"
	p.Chats[-30] = r
	hold := holdProbe{make(chan struct{}), make(chan struct{})}
	g := New(db, func() telegram.Policy { return p }, func(v store.Turn) (session.Stream, error) {
		if v.Scope.Chat == -30 {
			return stub{}, nil
		}
		return hold, nil
	})
	defer g.Close()
	g.live = map[int64]*Live{}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	input(t, g, update(1, "busy"))
	done := make(chan error, 1)
	go func() { done <- g.WorkLane(ctx, store.Chat) }()
	select {
	case <-ctx.Done():
		t.Fatal("chat didn't start")
	case <-hold.entered:
	}
	other := update(2, "waiting")
	other.Message.Thread = 8
	input(t, g, other)
	if err := g.WorkLane(ctx, store.Research); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("reserved lane claimed private request", err)
	}
	for n := int64(3); n <= 5; n++ {
		u := update(n, "same tag")
		u.Message.Chat.ID = -30
		a := input(t, g, u)
		if l := g.LiveFor(a.Seq); l == nil || l.NoteText() == "" {
			t.Fatal("no queue feedback")
		}
	}
	must(t, g.WorkLane(ctx, store.Research))
	d := deliver(t, g, 20)
	if d.Seq != 3 || d.Scope.Chat != -30 || d.Body != "same tag\nprivate detail" {
		t.Fatal("wrong or repeated answer", d)
	}
	close(hold.release)
	must(t, <-done)
}

func TestTypingRefreshAndCancel(t *testing.T) {
	p := policy()
	in, err := p.Admit(update(1, "work"))
	must(t, err)
	g := New(nil, func() telegram.Policy { return p }, nil)
	defer g.Close()
	calls := make(chan struct{}, 10)
	g.Typing = func(_ context.Context, scope telegram.Scope) error {
		if scope != in.Scope {
			t.Error("wrong scope")
		}
		calls <- struct{}{}
		return errors.New("transient")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); g.keepTyping(ctx, in.Scope, 20*time.Millisecond) }()
	for range 2 {
		select {
		case <-calls:
		case <-ctx.Done():
			t.Fatal("did not refresh")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("typing did not stop")
	}
}
