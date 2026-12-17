package gateway

import (
	"context"
	"database/sql"
	"path/filepath"
	"rolex/internal/backend/claude"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"testing"
	"time"
)

type holdProbe struct{ entered, release chan struct{} }

func (p holdProbe) Close() {}
func (p holdProbe) Send(ctx context.Context, text string, fn func(string)) (claude.Result, error) {
	close(p.entered)
	select {
	case <-p.release:
		return stub{}.Send(ctx, text, fn)
	case <-ctx.Done():
		return claude.Result{}, ctx.Err()
	}
}
func TestReadinessChatWhileBusyAndReplyAfterRestart(t *testing.T) {
	d := filepath.Join(t.TempDir(), "state")
	db := fresh(t, d)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	p := holdProbe{make(chan struct{}), make(chan struct{})}
	var orig, restored store.Turn
	g := New(db, policy, func(v store.Turn) (session.Stream, error) {
		if v.Job != 0 {
			orig = v
			return p, nil
		}
		return stub{}, nil
	})
	defer g.Close()
	j := input(t, g, update(1, "/job slow"))
	done := make(chan error, 1)
	go func() { done <- g.Work(ctx) }()
	select {
	case <-p.entered:
	case <-ctx.Done():
		t.Fatal("job not started")
	}
	input(t, g, update(2, "foreground"))
	must(t, g.Work(ctx))
	m := deliver(t, g, 202)
	if m.Job != 0 || m.Source != 102 || !strings.Contains(m.Body, "foreground") || ctx.Err() != nil {
		t.Fatal("chat blocked")
	}
	t.Log("foreground delivered during job")
	close(p.release)
	must(t, <-done)
	r := deliver(t, g, 201)
	if j.Job == 0 || r.Job != j.Job || r.Source != 101 || r.Scope.Thread != 7 || !strings.Contains(r.Body, "slow") {
		t.Fatal("wrong completion")
	}
	g.Close()
	db.Close()
	db = fresh(t, d)
	g = New(db, policy, func(v store.Turn) (session.Stream, error) { restored = v; return stub{}, nil })
	defer g.Close()
	u := update(3, "continue")
	u.Message.Reply = &telegram.Message{ID: 201, From: telegram.User{ID: 11, Bot: true}, Chat: u.Message.Chat, Topic: true, Thread: 7}
	input(t, g, u)
	must(t, g.Work(ctx))
	if deliver(t, g, 203).Job != j.Job || restored.Native != orig.Native || !restored.Resume {
		t.Fatal("reply not resumed")
	}
	t.Log("job ID and native binding restored after DB reopen")
}

func TestReadinessInterruptedJobAndQueuedJob(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	db := fresh(t, dir)
	p := policy()
	push := func(id int64, text string) store.Action {
		in, e := p.Admit(update(id, text))
		must(t, e)
		a, e := db.Accept(in)
		must(t, e)
		return a
	}
	a := push(1, "/job first")
	b := push(2, "/job second")
	one, e := db.Claim(p)
	must(t, e)
	if a.Job == 0 || b.Job == 0 || a.Job == b.Job || one.Job != a.Job {
		t.Fatal("job admission")
	}
	db.Close()
	db = fresh(t, dir)
	if !push(1, "/job first").Duplicate || db.Finish(one, "late", nil, true) != store.Stale {
		t.Fatal("duplicate or stale accepted")
	}
	two, e := db.Claim(p)
	must(t, e)
	if two.Job != b.Job || two.Resume {
		t.Fatal("queue lost")
	}
	must(t, db.Finish(two, "finish", nil, true))
	if _, e = db.Claim(p); e != sql.ErrNoRows {
		t.Fatal("replayed in-flight job")
	}
	out, e := db.TakeDelivery()
	must(t, e)
	if out.Job != a.Job || !strings.Contains(out.Body, "중단") {
		t.Fatal("missing uncertainty notice")
	}
	must(t, db.CompleteDelivery(out, 411, false))
	out, e = db.TakeDelivery()
	must(t, e)
	if out.Job != b.Job {
		t.Fatal("unexpected delivery")
	}
	t.Log("queued job claimable, interrupted job not replayed, stale finish rejected")
}
