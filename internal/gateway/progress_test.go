package gateway

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"testing"
)

func TestProgressLifecycle(t *testing.T) {
	for _, mode := range []string{"finish", "cancel", "revoke", "lost-ack", "crash"} {
		t.Run(mode, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "state")
			db := fresh(t, dir)
			p := policy()
			g := New(db, func() telegram.Policy { return p }, nil)
			defer g.Close()
			ctx := context.Background()
			a := input(t, g, update(1, "/job private-value"))
			turn, e := db.Claim(p)
			must(t, e)
			if a.Job == 0 || turn.Job != a.Job {
				t.Fatal("claim")
			}
			inspect, e := sql.Open("sqlite", filepath.Join(dir, "rolex.db"))
			must(t, e)
			defer inspect.Close()
			check := func(query string, want int) {
				t.Helper()
				var n int
				must(t, inspect.QueryRow(query).Scan(&n))
				if n != want {
					t.Fatalf("got %d, want %d", n, want)
				}
			}
			idle := func() {
				t.Helper()
				if _, e := db.TakeDelivery(); !errors.Is(e, sql.ErrNoRows) {
					t.Fatalf("unexpected delivery %v", e)
				}
			}
			check(`select due-started from job_clock`, 60)
			idle()
			_, e = inspect.Exec(`update job_clock set started=unixepoch()-66,due=unixepoch()-6`)
			must(t, e)
			if mode == "revoke" {
				delete(p.Chats[-20].Admins, 42)
				must(t, g.Deliver(ctx, func(context.Context, store.Delivery) (int64, error) { t.Fatal("sent after revoke"); return 0, nil }))
				check(`select count(*) from progress where state='blocked'`, 1)
				idle()
				return
			}
			if mode == "crash" {
				d, e := db.TakeDelivery()
				must(t, e)
				if d.ProgressID == 0 {
					t.Fatal("expected heartbeat")
				}
				db.Close()
				db = fresh(t, dir)
				check(`select count(*) from progress where state='unknown'`, 1)
				d, e = db.TakeDelivery()
				must(t, e)
				if d.ProgressID != 0 || !strings.Contains(d.Body, "중단") {
					t.Fatal("replayed stale heartbeat")
				}
				idle()
				return
			}
			if mode == "lost-ack" {
				err := errors.New("lost")
				if !errors.Is(g.Deliver(ctx, func(context.Context, store.Delivery) (int64, error) { return 0, err }), err) {
					t.Fatal("ack")
				}
				check(`select count(*) from progress where state='unknown'`, 1)
				idle()
				return
			}
			d := deliver(t, g, 510)
			if d.ProgressID == 0 || d.Source != 101 || d.Scope.Thread != 7 || !strings.Contains(d.Body, "1분") || strings.Contains(d.Body, "private") {
				t.Fatal("unsafe progress")
			}
			idle()
			check(`select count(*) from job_clock where due-unixepoch() between 590 and 600`, 1)
			if mode == "cancel" {
				if !input(t, g, update(2, "/stop 1")).Stop {
					t.Fatal("stop missed")
				}
				if deliver(t, g, 511).ProgressID != 0 {
					t.Fatal("expected stop")
				}
				check(`select count(*) from job_clock`, 0)
				idle()
				return
			}
			_, e = inspect.Exec(`update job_clock set started=unixepoch()-662,due=unixepoch()-2`)
			must(t, e)
			if d = deliver(t, g, 512); d.ProgressID == 0 || !strings.Contains(d.Body, "11분") {
				t.Fatal("next interval")
			}
			idle()
			must(t, db.Finish(turn, "finished", nil, true))
			check(`select count(*) from job_clock`, 0)
			d = deliver(t, g, 513)
			if d.ProgressID != 0 || d.Job != a.Job || !strings.Contains(d.Body, "finished") {
				t.Fatal("missing final")
			}
			idle()
			u := update(2, "next")
			u.Message.Reply = &telegram.Message{ID: 510, From: telegram.User{ID: 11, Bot: true}, Chat: u.Message.Chat, Topic: true, Thread: 7}
			if input(t, g, u).Job != a.Job {
				t.Fatal("heartbeat reply detached")
			}
		})
	}
}
