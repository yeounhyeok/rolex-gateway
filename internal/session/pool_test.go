package session

import (
	"context"
	"errors"
	"rolex/internal/backend/claude"
	"testing"
	"time"
)

type held struct {
	start  chan struct{}
	finish chan struct{}
	closed chan struct{}
}

func (h held) Send(ctx context.Context, s string, d func(string)) (claude.Result, error) {
	select {
	case <-h.start:
	default:
		close(h.start)
	}
	select {
	case <-ctx.Done():
		return claude.Result{}, ctx.Err()
	case <-h.finish:
		return claude.Result{Text: "ok"}, nil
	}
}
func (h held) Close() { close(h.closed) }
func TestExclusiveAccountAndSwitch(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pool := New()
	defer pool.Close()
	h := held{make(chan struct{}), make(chan struct{}), make(chan struct{})}
	done := make(chan error, 1)
	check := func() error { return nil }
	go func() {
		_, e := pool.Turn(ctx, "thread1", "one", func() (Stream, error) { return h, nil }, "", nil, check)
		done <- e
	}()
	select {
	case <-h.start:
	case <-ctx.Done():
		t.Fatal("timeout")
	}
	wait, stop := context.WithTimeout(ctx, 50*time.Millisecond)
	defer stop()
	_, e := pool.Turn(wait, "thread2", "one", func() (Stream, error) { t.Error("same login opened twice"); return nil, claude.ErrAccount }, "", nil, check)
	if !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	other := held{make(chan struct{}), make(chan struct{}), make(chan struct{})}
	close(other.finish)
	if _, e = pool.Turn(ctx, "thread2", "two", func() (Stream, error) { return other, nil }, "", nil, check); e != nil {
		t.Fatal(e)
	}
	pool.DiscardIdle()
	select {
	case <-h.closed:
		t.Fatal("active turn killed")
	default:
	}
	close(h.finish)
	if e = <-done; e != nil {
		t.Fatal(e)
	}
	select {
	case <-h.closed:
	default:
		t.Fatal("old model kept")
	}
}
func TestWarmProcessNeverCarriesWebToolsIntoLocalTurn(t *testing.T) {
	p := New()
	defer p.Close()
	var starts int
	for _, local := range []bool{false, true, true, false} {
		ctx := claude.WithLocalOnly(context.Background(), local)
		_, e := p.Turn(ctx, "one", "seat", func() (Stream, error) {
			starts++
			h := held{make(chan struct{}), make(chan struct{}), make(chan struct{})}
			close(h.finish)
			return h, nil
		}, "", nil, func() error { return nil })
		if e != nil {
			t.Fatal(e)
		}
	}
	if starts != 3 {
		t.Fatal(starts)
	}
}

func TestDirectParallelSessions(t *testing.T) {
	p := NewDirect()
	defer p.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 7)
	release := make(chan struct{})
	check := func() error { return nil }
	for i, account := range []string{"one", "one", "two", "two", "codex:a", "codex:b", "codex:c"} {
		h := held{make(chan struct{}), release, make(chan struct{})}
		key := string(rune('a'+i)) + ":model"
		go func() {
			_, err := p.Turn(ctx, key, account, func() (Stream, error) { return h, nil }, "", nil, check)
			done <- err
		}()
		select {
		case <-h.start:
		case <-ctx.Done():
			t.Fatal("blocked", key)
		}
		if i <= 1 {
			sub, end := context.WithTimeout(ctx, 30*time.Millisecond)
			other := "a:another"
			if i == 1 {
				other = "extra:model"
			}
			_, err := p.Turn(sub, other, "one", func() (Stream, error) {
				t.Error("overlapping session or account overflow")
				return nil, claude.ErrAccount
			}, "", nil, check)
			end()
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal(err)
			}
		}
	}
	close(release)
	for range 7 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}
