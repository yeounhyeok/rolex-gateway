package worker

import (
	"context"
	"path/filepath"
	"rolex/internal/store"
	"testing"
	"time"
)

type waitingTurns struct {
	db      *store.Store
	started chan int64
	release chan struct{}
}

func (w waitingTurns) Work(ctx context.Context) error {
	turn, err := w.db.Claim(rule())
	if err != nil {
		return err
	}
	w.started <- turn.Seq
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-w.release:
		return w.db.Finish(turn, "ok", nil, true)
	}
}

func TestSevenInterchangeableWorkers(t *testing.T) {
	for _, kind := range []string{"chat", "jobs", "mixed"} {
		t.Run(kind, func(t *testing.T) {
			db, err := store.Open(filepath.Join(t.TempDir(), "db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			for n := int64(1); n <= 8; n++ {
				msg := sample(n, "hold")
				msg.Message.Thread = n + 5
				if kind == "jobs" || kind == "mixed" && n%2 == 0 {
					msg.Message.Text = "/job hold"
				}
				in, err := rule().Admit(msg)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = db.Accept(in); err != nil {
					t.Fatal(err)
				}
			}
			w := waitingTurns{db, make(chan int64, 8), make(chan struct{}, 1)}
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			_, wait := Direct(ctx, w)
			defer func() { cancel(); wait() }()
			for range 7 {
				select {
				case id := <-w.started:
					if id > 7 {
						t.Fatal("skipped queued turn", id)
					}
				case <-ctx.Done():
					t.Fatal("slots reserved for another category")
				}
			}
			select {
			case <-w.started:
				t.Fatal("exceeded seven workers")
			case <-time.After(30 * time.Millisecond):
			}
			w.release <- struct{}{}
			select {
			case id := <-w.started:
				if id != 8 {
					t.Fatal(id)
				}
			case <-ctx.Done():
				t.Fatal("eighth did not start")
			}
		})
	}
}
