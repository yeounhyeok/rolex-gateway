package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"rolex/internal/worker"
	"strings"
	"testing"
	"time"
)

func grantExample() testGrant {
	return testGrant{Since: time.Now().Unix() - 10, Bot: "rolex_test_bot", ID: 10, Owner: 42, Group: -20, Topic: 7, Exclusive: true, Until: time.Now().Unix() + 120, Mode: "diagnostic"}
}
func TestGrantBounds(t *testing.T) {
	a := grantExample()
	if !a.valid() {
		t.Fatal("test grant")
	}
	for _, bad := range []func(*testGrant){func(b *testGrant) { b.Bot = "HERMES_ROLEX_BOT" }, func(b *testGrant) { b.Exclusive = false }, func(b *testGrant) { b.Native = true }, func(b *testGrant) { b.Mode = "haiku" }, func(b *testGrant) { b.Planner = true }, func(b *testGrant) { b.Until = 1 }, func(b *testGrant) { b.Topic = 0 }} {
		b := a
		bad(&b)
		if b.valid() {
			t.Fatal("unsafe grant")
		}
	}
	p, s := a.policy()
	if !p.Allows(s, true) {
		t.Fatal("owner")
	}
	u := testUpdate(4, "/job demo")
	if _, e := p.Admit(u); e == nil {
		t.Fatal("stale pre-lease message")
	}
	u.Message.Date = time.Now().Unix()
	if _, e := p.Admit(u); e != nil {
		t.Fatal(e)
	}
	u.Message.Thread = 8
	if _, e := p.Admit(u); e == nil {
		t.Fatal("unbound topic")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "telegram-test.json")
	b, _ := json.Marshal(a)
	if os.WriteFile(file, b, 0600) != nil {
		t.Fatal("setup")
	}
	if v, e := grantAt(dir); e != nil || v != a {
		t.Fatal("grant load")
	}
	if os.Chmod(file, 0644) != nil {
		t.Fatal("chmod")
	}
	if _, e := grantAt(dir); e == nil {
		t.Fatal("public grant")
	}
	l, e := testLock(dir, "front.lock")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	if x, e := testLock(dir, "front.lock"); e == nil {
		x.Close()
		t.Fatal("two front ends")
	}
}

type queueWire struct {
	in  chan telegram.Update
	out chan store.Delivery
	ack chan store.Action
}

func (q queueWire) PollOnce(ctx context.Context, f func(telegram.Update) (store.Action, error)) (int, error) {
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case u := <-q.in:
		a, e := f(u)
		select {
		case q.ack <- a:
		case <-ctx.Done():
		}
		return 1, e
	}
}
func (q queueWire) Send(ctx context.Context, d store.Delivery) (int64, error) {
	select {
	case q.out <- d:
		return d.Source + 100, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}
func TestBridgeConcurrent(t *testing.T) {
	dir, e := os.MkdirTemp("", "rt-")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(dir)
	p, _ := grantExample().policy()
	policy := func() telegram.Policy { return p }
	db, e := store.Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	g := diagnosticEngine(db, policy)
	defer g.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	ready := make(chan struct{})
	end := make(chan error, 1)
	go func() { end <- worker.Serve(ctx, dir, g, ready) }()
	select {
	case <-ready:
	case e := <-end:
		t.Fatal(e)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	defer func() {
		cancel()
		if e := <-end; e != nil {
			t.Error(e)
		}
	}()
	q := queueWire{make(chan telegram.Update, 8), make(chan store.Delivery, 8), make(chan store.Action, 8)}
	w := worker.Client{Path: filepath.Join(dir, "worker.sock")}
	front, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- pump(front, q, w, policy) }()
	defer func() {
		stop()
		if e := <-done; e != nil {
			t.Error(e)
		}
	}()
	send := func(u telegram.Update) store.Action {
		t.Helper()
		u.Message.Date = time.Now().Unix()
		q.in <- u
		select {
		case a := <-q.ack:
			return a
		case <-ctx.Done():
			t.Fatal("no ack")
			return store.Action{}
		}
	}
	expect := func(id int64, match string) {
		t.Helper()
		select {
		case d := <-q.out:
			if d.Source != id+100 || d.Scope.Thread != 7 || !strings.Contains(d.Body, match) {
				t.Fatalf("unexpected delivery: source %d, scope %d, body %q", d.Source, d.Scope.Thread, d.Body)
			}
		case <-ctx.Done():
			t.Fatal("no delivery")
		}
	}
	job := testUpdate(1, "/job demo")
	if send(job).Job != 1 || !send(job).Duplicate {
		t.Fatal("dedup")
	}
	wrong := testUpdate(2, "wrong")
	wrong.Message.Thread = 8
	if !send(wrong).Ignored {
		t.Fatal("cross topic")
	}
	send(testUpdate(3, "안녕하세요"))
	expect(3, "대화 수신")
	send(testUpdate(4, "/status 1"))
	expect(4, "진행 중")
	if !send(testUpdate(5, "/stop 1")).Stop {
		t.Fatal("cancel")
	}
	expect(5, "")
	t.Log("Unix socket, durable dedup, cross-topic denial, concurrent chat, /status and /stop passed")
}
