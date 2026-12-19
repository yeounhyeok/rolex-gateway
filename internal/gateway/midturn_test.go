package gateway

import (
	"context"
	"path/filepath"
	"rolex/internal/backend/claude"
	"rolex/internal/backend/codex"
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

func TestProgressMentionsDuringRunningChat(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db := fresh(t, filepath.Join(t.TempDir(), "db"))
	var seen []string
	p := gate{new(sync.Once), make(chan struct{}), make(chan struct{}), &seen}
	g := New(db, policy, func(store.Turn) (session.Stream, error) { return p, nil })
	defer g.Close()
	g.live = map[int64]*Live{}
	g.yolo = true
	input(t, g, update(1, "GPU 다시 측정해줘"))
	done := make(chan error, 1)
	go func() { done <- g.Work(ctx) }()
	select {
	case <-p.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	g.LiveFor(1).add(claude.ToolMark + "🔧 Bash: private-command")
	for i, text := range []string{"언제끝나? @test_bot", "@test_bot 뭐하니"} {
		a := input(t, g, update(2+int64(i), text))
		if a.Queued || a.Stop || a.CollectFor != 0 {
			t.Fatal("unexpected interruption")
		}
		d := deliver(t, g, 201+int64(i))
		if d.Command != "/status" || !strings.Contains(d.Body, "도구 1회") || strings.Contains(d.Body, "private-command") {
			t.Fatal(d)
		}
	}
	close(p.free)
	must(t, <-done)
	if d := deliver(t, g, 299); d.Seq != 1 || len(seen) != 1 || g.LiveFor(1).ClosedText() != "" {
		t.Fatal("original task interrupted or replayed")
	}
}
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

func TestOwnerMessagesInterruptAndResume(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db := fresh(t, filepath.Join(t.TempDir(), "db"))
	var seen []string
	p := gate{new(sync.Once), make(chan struct{}), make(chan struct{}), &seen}
	g := New(db, policy, func(store.Turn) (session.Stream, error) { return p, nil })
	defer g.Close()
	g.live = map[int64]*Live{}
	g.yolo = true
	g.model = "sonnet"
	g.history = &privateHistory{}
	g.harness = &harness{guards: map[int64]func(context.Context) bool{-20: func(context.Context) bool { return true }}}
	must(t, g.EnableRouting(codex.Config{}))
	input(t, g, update(1, "first task"))
	done := make(chan error, 1)
	go func() { done <- g.Work(ctx) }()
	select {
	case <-p.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if a := input(t, g, update(2, "?")); a.Stop || a.Queued {
		t.Fatal("status interrupted")
	}
	if a := input(t, g, update(3, "/queue extra")); a.Stop || !a.Queued {
		t.Fatal("queue interrupted")
	}
	if a := input(t, g, update(4, "correction")); !a.Stop || !a.Queued {
		t.Fatal("plain text did not interrupt")
	}
	must(t, <-done)
	must(t, g.Work(ctx))
	if len(seen) != 2 || !strings.Contains(seen[1], "first task") || !strings.HasSuffix(seen[1], "extra\n\ncorrection") || !strings.Contains(g.LiveFor(1).ClosedText(), "이어") {
		t.Fatal("interrupted prompt not carried", seen)
	}
	if d := deliver(t, g, 301); d.Command != "/status" {
		t.Fatal("stale answer")
	}
	if d := deliver(t, g, 302); d.Seq != 3 {
		t.Fatal("wrong answer")
	}
	input(t, g, update(5, "next"))
	must(t, g.Work(ctx))
	if seen[2] != "[ROLEX 요청 5]\nnext" {
		t.Fatal("duplicate carry", seen[2])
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
	deliver(t, g, 301)
	if a := input(t, g, update(3, "/now")); a.Stop || a.Queued {
		t.Fatal("nothing to interrupt")
	}
	if d := deliver(t, g, 302); d.Command != "/now" || !strings.Contains(d.Body, "/now") {
		t.Fatal("missing hint")
	}
}

func TestNowMenuReleasesWaitingChat(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "db"))
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	var seen []string
	p := gate{new(sync.Once), make(chan struct{}), make(chan struct{}), &seen}
	g := New(db, policy, func(store.Turn) (session.Stream, error) { return p, nil })
	defer g.Close()
	g.live = map[int64]*Live{}
	input(t, g, update(1, "original"))
	done := make(chan error, 1)
	go func() { done <- g.Work(ctx) }()
	select {
	case <-p.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if a := input(t, g, update(2, "/now")); a.Stop || a.Queued {
		t.Fatal("cancelled with no replacement")
	}
	b := input(t, g, update(3, "/queue next"))
	must(t, db.TrackLive(b.Seq, 501))
	other := update(4, "/now")
	other.Message.Thread = 8
	if a := input(t, g, other); a.Stop || a.Queued {
		t.Fatal("crossed topics")
	}
	press := update(5, "/now@test_bot")
	reply := *update(1, "").Message
	reply.From.ID, reply.From.Bot, reply.ID = 11, true, 501
	press.Message.Reply = &reply
	if a := input(t, g, press); !a.Stop || a.Queued {
		t.Fatal("didn't interrupt", a)
	}
	if !input(t, g, press).Duplicate {
		t.Fatal("duplicate click")
	}
	must(t, <-done)
	must(t, g.Work(ctx))
	if strings.Join(seen, "|") != "original|next" || g.LiveFor(1).ClosedText() == "" || g.LiveFor(b.Seq).NoteText() != "" {
		t.Fatal("dropped or duplicated prompt", seen)
	}
	if a := input(t, g, update(6, "/now")); a.Stop || a.Queued {
		t.Fatal("replayed completed chat")
	}
}
