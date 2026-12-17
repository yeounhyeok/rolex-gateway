package gateway

import (
	"context"
	"path/filepath"
	"rolex/internal/backend/claude"
	"rolex/internal/session"
	"rolex/internal/store"
	"strings"
	"sync"
	"testing"
	"time"
)

// gate blocks the first Send only; later turns on the warm process answer at once.
type gate struct {
	once          *sync.Once
	entered, free chan struct{}
	seen          *[]string
}

func (p gate) Close() {}
func (p gate) Send(ctx context.Context, text string, fn func(string)) (claude.Result, error) {
	hold := false
	*p.seen = append(*p.seen, text)
	p.once.Do(func() { hold = true; close(p.entered) })
	if hold {
		select {
		case <-p.free:
		case <-ctx.Done():
			return claude.Result{}, ctx.Err()
		}
	}
	return stub{}.Send(ctx, text, fn)
}

// Messages typed while an answer runs are kept, merged in order, and /now cancels without losing them.
func TestMidTurnInput(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "state"))
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var seen []string
	p := gate{new(sync.Once), make(chan struct{}), make(chan struct{}), &seen}
	g := New(db, policy, func(v store.Turn) (session.Stream, error) {
		return p, nil
	})
	defer g.Close()
	g.live = map[int64]*Live{}
	input(t, g, update(1, "첫 질문"))
	done := make(chan error, 1)
	go func() { done <- g.Work(ctx) }()
	<-p.entered
	a := input(t, g, update(2, "추가 하나"))
	b := input(t, g, update(3, "추가 둘"))
	if !a.Queued || !b.Queued || g.LiveFor(a.Seq) == nil || !strings.Contains(g.LiveFor(a.Seq).NoteText(), "/now") {
		t.Fatal("queued notice missing")
	}
	close(p.free)
	must(t, <-done)
	must(t, g.Work(ctx))
	if len(seen) != 2 || !strings.Contains(seen[1], "추가 하나") || !strings.Contains(seen[1], "추가 둘") || strings.Index(seen[1], "하나") > strings.Index(seen[1], "둘") {
		t.Fatalf("not merged in order: %q", seen)
	}
	if g.LiveFor(b.Seq) == nil || g.LiveFor(b.Seq).ClosedText() == "" || g.LiveFor(a.Seq).NoteText() != "" {
		t.Fatal("merged notice not closed or started notice kept")
	}
}

func TestNowInterruptsRunningChat(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "state"))
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var sink []string
	p := gate{new(sync.Once), make(chan struct{}), make(chan struct{}), &sink}
	n := 0
	var last string
	g := New(db, policy, func(v store.Turn) (session.Stream, error) {
		n++
		last = v.Text
		return p, nil
	})
	defer g.Close()
	input(t, g, update(1, "오래 걸리는 일"))
	done := make(chan error, 1)
	go func() { done <- g.Work(ctx) }()
	<-p.entered
	a := input(t, g, update(2, "/now 그거 말고 이거"))
	if !a.Stop {
		t.Fatal("/now must cancel the running turn")
	}
	<-done
	must(t, g.Work(ctx))
	if last != "그거 말고 이거" {
		t.Fatalf("command word leaked into text: %q", last)
	}
	if _, e := g.Ingest(update(3, "/now")); e == nil {
		t.Fatal("/now without text must be rejected")
	}
}
