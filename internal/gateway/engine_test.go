package gateway

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"rolex/internal/backend/claude"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"testing"
	"time"
)

func policy() telegram.Policy {
	return telegram.Policy{Bot: "test_bot", BotID: 11, Chats: map[int64]telegram.Rule{-20: {Profile: "group", Workspace: "test", Access: "chat", Users: map[int64]bool{42: true, 43: true}, Admins: map[int64]bool{42: true}, Free: true}}}
}
func update(id int64, text string) telegram.Update {
	return telegram.Update{ID: id, Message: &telegram.Message{ID: id + 100, Chat: telegram.Chat{ID: -20, Type: "supergroup", Forum: true}, From: telegram.User{ID: 42}, Thread: 7, Topic: true, Text: text}}
}

type stub struct{ start chan struct{} }

func (s stub) Close() {}
func (s stub) Send(ctx context.Context, text string, _ func(string)) (claude.Result, error) {
	if s.start != nil {
		close(s.start)
		<-ctx.Done()
		return claude.Result{}, ctx.Err()
	}
	return claude.Result{Text: text + "\nprivate detail", Usage: []byte(`{"input_tokens":2}`)}, nil
}
func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func fresh(t *testing.T, path string) *store.Store {
	t.Helper()
	db, e := store.Open(path)
	must(t, e)
	t.Cleanup(db.Close)
	return db
}
func input(t *testing.T, g *Engine, u telegram.Update) store.Action {
	t.Helper()
	a, e := g.Ingest(u)
	must(t, e)
	return a
}
func deliver(t *testing.T, g *Engine, id int64) store.Delivery {
	t.Helper()
	var d store.Delivery
	must(t, g.Deliver(context.Background(), func(_ context.Context, x store.Delivery) (int64, error) { d = x; return id, nil }))
	if d.Seq == 0 {
		t.Fatal("missing delivery")
	}
	return d
}
func TestScopeReuseRestartAndReceipt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	db := fresh(t, path)
	var opens []store.Turn
	create := func(turn store.Turn) (session.Stream, error) { opens = append(opens, turn); return stub{}, nil }
	g := New(db, policy, create)
	defer g.Close()
	ctx := context.Background()
	u := update(1, "hello")
	input(t, g, u)
	if !input(t, g, u).Duplicate {
		t.Fatal("duplicate admitted")
	}
	must(t, g.Work(ctx))
	d := deliver(t, g, 201)
	if d.Scope.Destination()["message_thread_id"] != int64(7) || d.Source != 101 {
		t.Fatal(d)
	}
	input(t, g, update(2, "again"))
	must(t, g.Work(ctx))
	deliver(t, g, 202)
	if len(opens) != 1 {
		t.Fatal("warm restart")
	}
	a := input(t, g, update(3, "/job build"))
	must(t, g.Work(ctx))
	job := deliver(t, g, 203)
	if job.Job == 0 || job.Job != a.Job || opens[0].Native == opens[1].Native {
		t.Fatal("job collision")
	}
	input(t, g, update(4, fmt.Sprintf("/receipt %d", a.Job)))
	receipt := deliver(t, g, 204)
	if !strings.Contains(receipt.Body, "build") || strings.Contains(receipt.Body, "detail") {
		t.Fatal(receipt)
	}
	reply := update(5, "next")
	reply.Message.Reply = &telegram.Message{ID: 203, From: telegram.User{ID: 11, Bot: true}, Chat: reply.Message.Chat, Topic: true, Thread: 7}
	input(t, g, reply)
	must(t, g.Work(ctx))
	if deliver(t, g, 205).Job != a.Job || len(opens) != 2 {
		t.Fatal("job reply lost")
	}
	reply.ID = 6
	reply.Message.ID = 106
	reply.Message.From.ID = 43
	input(t, g, reply)
	if deliver(t, g, 206).Job != 0 || g.Work(ctx) != sql.ErrNoRows {
		t.Fatal("foreign reply")
	}
	g.Close()
	db.Close()
	db = fresh(t, path)
	g = New(db, policy, create)
	defer g.Close()
	if !input(t, g, u).Duplicate {
		t.Fatal("duplicate after restart")
	}
	input(t, g, update(7, "back"))
	must(t, g.Work(ctx))
	deliver(t, g, 207)
	if !opens[2].Resume || opens[2].Native != opens[0].Native {
		t.Fatal("wrong resume")
	}
	other := update(8, "different topic")
	other.Message.Thread = 8
	input(t, g, other)
	must(t, g.Work(ctx))
	if deliver(t, g, 208).Scope.Thread != 8 || opens[3].Native == opens[0].Native {
		t.Fatal("topic leak")
	}
	input(t, g, update(9, "/new"))
	must(t, g.Work(ctx))
	deliver(t, g, 209)
	input(t, g, update(10, "fresh"))
	must(t, g.Work(ctx))
	if opens[4].Resume || opens[4].Native == opens[0].Native {
		t.Fatal("reset failed")
	}
}
func TestStopBypassesBusyLane(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "db"))
	started := make(chan struct{})
	g := New(db, policy, func(store.Turn) (session.Stream, error) { return stub{started}, nil })
	defer g.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	input(t, g, update(1, "slow"))
	done := make(chan error, 1)
	go func() { done <- g.Work(ctx) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("not started")
	}
	input(t, g, update(2, "queued"))
	if g.Work(ctx) != sql.ErrNoRows {
		t.Fatal("not serialized")
	}
	wrong := update(3, "/stop")
	wrong.Message.Thread = 8
	if input(t, g, wrong).Stop {
		t.Fatal("cross stop")
	}
	if !input(t, g, update(4, "/stop")).Stop {
		t.Fatal("not stopped")
	}
	select {
	case e := <-done:
		must(t, e)
	case <-ctx.Done():
		t.Fatal("did not cancel")
	}
	deliver(t, g, 201)
	deliver(t, g, 202)
	if g.Work(ctx) != sql.ErrNoRows || g.Deliver(ctx, nil) != sql.ErrNoRows {
		t.Fatal("stale output")
	}
}
func TestRevokedAndUncertain(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "db"))
	p := policy()
	calls := 0
	g := New(db, func() telegram.Policy { return p }, func(store.Turn) (session.Stream, error) { calls++; return stub{}, nil })
	defer g.Close()
	ctx := context.Background()
	input(t, g, update(1, "queued"))
	p = telegram.Policy{}
	must(t, g.Work(ctx))
	if calls != 0 {
		t.Fatal("revoked execution")
	}
	p = policy()
	input(t, g, update(2, "allowed"))
	must(t, g.Work(ctx))
	p = telegram.Policy{}
	must(t, g.Deliver(ctx, nil))
	p = policy()
	input(t, g, update(3, "uncertain"))
	must(t, g.Work(ctx))
	sentinel := errors.New("uncertain")
	if g.Deliver(ctx, func(context.Context, store.Delivery) (int64, error) { return 0, sentinel }) != sentinel || g.Deliver(ctx, nil) != sql.ErrNoRows {
		t.Fatal("unexpected resend")
	}
}
