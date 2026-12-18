package gateway

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
)

func TestRestartPreservesSessionAndNotifiesOnlyAfterPoll(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	db := fresh(t, path)
	var opened []store.Turn
	create := func(turn store.Turn) (session.Stream, error) { opened = append(opened, turn); return stub{}, nil }
	g := New(db, policy, create)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	blocked := errors.New("detached process")
	g.RestartCheck = func(context.Context) error { return blocked }
	input(t, g, update(1, "original"))
	u := update(2, "/restart@test_bot")
	cmd := input(t, g, u)
	if cmd.Queued || cmd.Stop || !input(t, g, u).Duplicate {
		t.Fatal("restart became an agent turn or was replayed")
	}
	// Multiple distinct requests before shutdown should share one process restart.
	input(t, g, update(3, "/restart"))
	ack := deliver(t, g, 502)
	if ack.Command != "/restart" || ack.RestartAckID != 0 || !strings.Contains(ack.Body, "접수") {
		t.Fatal(ack)
	}
	deliver(t, g, 503)
	if ok, err := g.TryRestart(ctx, cancel); ok || err != nil {
		t.Fatal("queued work bypassed", err)
	}
	must(t, g.Work(ctx))
	if ok, err := g.TryRestart(ctx, cancel); ok || err != nil {
		t.Fatal("outbox bypassed", err)
	}
	deliver(t, g, 501)
	input(t, g, update(4, "/status"))
	if !strings.Contains(deliver(t, g, 504).Body, "재시작 대기") {
		t.Fatal("status did not show restart")
	}
	if ok, err := g.TryRestart(ctx, cancel); ok || err != blocked || ctx.Err() != nil {
		t.Fatal("child guard bypassed", err)
	}
	requested, err := db.ConfirmRestart()
	must(t, err)
	if requested {
		t.Fatal("same-process request treated as a completed restart")
	}
	if _, err := db.TakeDelivery(); err != sql.ErrNoRows {
		t.Fatal("premature confirmation", err)
	}
	g.RestartCheck = func(context.Context) error { return nil }
	if ok, err := g.TryRestart(ctx, cancel); !ok || err != nil || ctx.Err() == nil {
		t.Fatal("gateway failed to drain", err)
	}
	if _, err := g.Ingest(update(5, "later")); err != context.Canceled {
		t.Fatal("late intake", err)
	}
	g.Close()
	db.Close()

	db = fresh(t, path)
	g = New(db, policy, create)
	defer g.Close()
	g.RestartCheck = func(context.Context) error { return nil }
	if _, err := db.TakeDelivery(); err != sql.ErrNoRows {
		t.Fatal("confirmation before getUpdates", err)
	}
	requested, err = db.ConfirmRestart()
	must(t, err)
	if !requested {
		t.Fatal("would also send an owner DM")
	}
	for _, id := range []int64{502, 503} {
		d := deliver(t, g, id+100)
		if d.RestartAckID != id || d.Scope != ack.Scope || !strings.Contains(d.Body, "재시작 완료") {
			t.Fatal(d)
		}
		for _, mid := range []int64{id, id + 100} {
			ok, e := db.KnownReply(telegram.Input{Scope: d.Scope, ReplyID: mid})
			if e != nil || !ok {
				t.Fatal("restart notification lost", mid, e)
			}
		}
	}
	requested, err = db.ConfirmRestart()
	must(t, err)
	if requested {
		t.Fatal("sent notification released twice")
	}
	if !input(t, g, u).Duplicate {
		t.Fatal("replayed restart")
	}
	if ok, err := g.TryRestart(context.Background(), func() { t.Fatal("restart loop") }); ok || err != nil {
		t.Fatal(err)
	}
	input(t, g, update(5, "later"))
	must(t, g.Work(context.Background()))
	if len(opened) != 2 || !opened[1].Resume || opened[1].Native != opened[0].Native {
		t.Fatal("lost session")
	}
	if d := deliver(t, g, 505); d.Command != "" {
		t.Fatal("unexpected replay", d)
	}
}

func TestRestartNeedsConfirmedAuthorizedDelivery(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "state"))
	p := policy()
	g := New(db, func() telegram.Policy { return p }, nil)
	defer g.Close()
	ctx := context.Background()
	if _, e := g.Ingest(update(1, "/restart")); e != telegram.Denied {
		t.Fatal("unmanaged instance")
	}
	g.RestartCheck = func(context.Context) error { return nil }
	for _, text := range []string{"/restart now", "/restart@other_bot"} {
		if _, e := g.Ingest(update(1, text)); e != telegram.Denied {
			t.Fatal(text, e)
		}
	}
	for _, change := range []func(*telegram.Message){
		func(m *telegram.Message) { m.From.ID = 43 }, func(m *telegram.Message) { m.ForwardOrigin = []byte("{}") },
		func(m *telegram.Message) { m.FileID = "id" }, func(m *telegram.Message) { m.ViaBot = &telegram.User{Bot: true} },
	} {
		u := update(1, "/restart")
		change(u.Message)
		if _, e := g.Ingest(u); e != telegram.Denied {
			t.Fatal("unauthorized restart", e)
		}
	}
	input(t, g, update(1, "/restart"))
	p.Chats[-20].Admins[42] = false
	must(t, g.Deliver(ctx, func(context.Context, store.Delivery) (int64, error) { t.Fatal("permission revoked"); return 0, nil }))
	p.Chats[-20].Admins[42] = true
	input(t, g, update(2, "/restart"))
	if g.Deliver(ctx, func(context.Context, store.Delivery) (int64, error) { return 0, context.DeadlineExceeded }) == nil {
		t.Fatal("send failure lost")
	}
	if ok, err := g.TryRestart(ctx, func() { t.Fatal("no confirmed receipt") }); ok || err != nil {
		t.Fatal(err)
	}
}
