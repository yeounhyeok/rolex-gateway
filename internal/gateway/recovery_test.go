package gateway

import (
	"context"
	"database/sql"
	"path/filepath"
	"rolex/internal/backend/claude"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"testing"
)

type revokingStream struct {
	revoke func()
	closed bool
}

func (s *revokingStream) Send(context.Context, string, func(string)) (claude.Result, error) {
	s.revoke()
	return claude.Result{Text: "must not be delivered"}, nil
}
func (s *revokingStream) Close() { s.closed = true }

func TestRevocationDuringTurnForgetsNative(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "state"))
	ctx := context.Background()
	p := policy()
	first := &revokingStream{revoke: func() { p = telegram.Policy{} }}
	var opened []store.Turn
	g := New(db, func() telegram.Policy { return p }, func(turn store.Turn) (session.Stream, error) {
		opened = append(opened, turn)
		if len(opened) == 1 {
			return first, nil
		}
		return stub{}, nil
	})
	defer g.Close()
	input(t, g, update(1, "initial"))
	must(t, g.Work(ctx))
	p = policy()
	if !first.closed || g.Deliver(ctx, nil) != sql.ErrNoRows {
		t.Fatal("revoked session or delivery survived")
	}
	input(t, g, update(2, "after regrant"))
	must(t, g.Work(ctx))
	deliver(t, g, 301)
	if len(opened) != 2 || opened[0].Native == opened[1].Native || opened[1].Resume {
		t.Fatal("reused blocked history")
	}
}

func TestRecoveryQuarantinesOnlyUncertainWork(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	db := fresh(t, dir)
	p := policy()
	if other, err := store.Open(dir); err == nil {
		other.Close()
		t.Fatal("second writer allowed")
	}
	push := func(id int64) store.Action {
		in, err := p.Admit(update(id, "probe"))
		must(t, err)
		a, err := db.Accept(in)
		must(t, err)
		return a
	}
	push(1)
	one, err := db.Claim(p)
	must(t, err)
	must(t, db.Finish(one, "in flight", nil, true))
	out, err := db.TakeDelivery()
	must(t, err)
	push(2)
	two, err := db.Claim(p)
	must(t, err)
	must(t, db.Finish(two, "still pending", nil, true))
	push(3)
	three, err := db.Claim(p)
	must(t, err)
	four := push(4)
	// Simulate loss of workers with one send and one execution unconfirmed.
	db.Close()
	db = fresh(t, dir)
	if !push(3).Duplicate || !push(1).Duplicate {
		t.Fatal("lost dedup on restart")
	}
	if db.Finish(three, "late", nil, true) != store.Stale || db.CompleteDelivery(out, 901, false) != store.Stale {
		t.Fatal("late completion accepted")
	}
	d, err := db.TakeDelivery()
	must(t, err)
	if d.Seq != two.Seq || d.Body != "still pending" {
		t.Fatal("wrong pending send")
	}
	must(t, db.CompleteDelivery(d, 902, false))
	if _, err = db.TakeDelivery(); err != sql.ErrNoRows {
		t.Fatal("uncertain send replayed", err)
	}
	next, err := db.Claim(p)
	must(t, err)
	if next.Seq != four.Seq || next.Resume || next.Native == three.Native {
		t.Fatal("uncertain execution replayed or resumed")
	}
	must(t, db.Finish(next, "ok", nil, true))
	if _, err = db.Claim(p); err != sql.ErrNoRows {
		t.Fatal("unexpected work", err)
	}
}
