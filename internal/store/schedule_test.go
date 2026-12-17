package store

import (
	"context"
	"path/filepath"
	"rolex/internal/telegram"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type testFence func(Occurrence) bool

func (f testFence) Held(o Occurrence) bool { return f(o) }
func TestRunOnceFence(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	s, e := Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { s.Close() }()
	scope := telegram.Scope{Bot: "test", Profile: "main", Kind: "topic", Chat: -20, Thread: 199, Sender: 42, Access: "a", Workspace: "w"}
	p := func() telegram.Policy {
		return telegram.Policy{Bot: "test", BotID: 11, Chats: map[int64]telegram.Rule{-20: {Profile: "main", Access: "a", Workspace: "w", Users: map[int64]bool{42: true}, Admins: map[int64]bool{42: true}}}}
	}
	occ := Occurrence{ID: "fixture", Revision: "r1", Due: time.Now().Add(-time.Minute), Target: scope}
	ok := testFence(func(o Occurrence) bool { return o.Target == scope })
	var calls atomic.Int32
	work := func(context.Context, Occurrence) error { calls.Add(1); return nil }
	ctx := context.Background()
	adjacent := occ
	adjacent.Target.Thread = 7
	if s.RunOnce(ctx, occ, nil, p, work) == nil || s.RunOnce(ctx, adjacent, ok, p, work) == nil {
		t.Fatal("no fence / wrong target")
	}
	var wg sync.WaitGroup
	var wins atomic.Int32
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.RunOnce(ctx, occ, ok, p, work) == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 || calls.Load() != 1 {
		t.Fatal(wins.Load(), calls.Load())
	}
	occ.Revision = "r2"
	occ.Due = occ.Due.In(time.FixedZone("KST", 9*3600))
	if s.RunOnce(ctx, occ, ok, p, work) == nil {
		t.Fatal("edit replay")
	}
	occ.ID = "revoked"
	i := 0
	lost := testFence(func(Occurrence) bool { i++; return i == 1 })
	if s.RunOnce(ctx, occ, lost, p, work) == nil {
		t.Fatal("lost fence")
	}
	occ.ID = "crash"
	func() {
		defer func() { _ = recover() }()
		_ = s.RunOnce(ctx, occ, ok, p, func(context.Context, Occurrence) error { panic("crash") })
	}()
	s.Close()
	s, e = Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	var st string
	if s.db.QueryRow(`SELECT state FROM scheduled_runs WHERE job_id='crash'`).Scan(&st) != nil || st != "unknown" || s.RunOnce(ctx, occ, ok, p, work) == nil || calls.Load() != 1 {
		t.Fatal("replayed after reopen")
	}
}
