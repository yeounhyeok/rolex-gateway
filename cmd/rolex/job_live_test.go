package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"rolex/internal/gateway"
	"rolex/internal/store"
	"rolex/internal/telegram"
)

// Model the independent runner's exit in the disposable owner fixture, then
// use the real watcher handoff, worker, renderer and durable outbox.
func checkLiveHandoff(t *testing.T, ctx context.Context, dir string, g *gateway.Engine, db *store.Store, owner telegram.Scope, topics map[telegram.Scope]string, parent *gateway.Live) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	inspect, err := sql.Open("sqlite", filepath.Join(dir, "db", "rolex.db"))
	must(err)
	defer inspect.Close()
	_, err = inspect.Exec(`INSERT INTO inbox(seq,bot,uid,scope,session,job,cmd,body,src,state)
        SELECT 222,bot,-222,scope,session,0,'/job','background fixture',src,'background' FROM inbox WHERE seq=?;
        INSERT INTO background(seq,parent,anchor,token,result) VALUES(222,?,?,'fixture',0)`, parent.Seq, parent.Seq, parent.Seq)
	must(err)
	must(db.CloseBackground(store.Background{Seq: 222, Token: "fixture", Finished: true}))
	done := make(chan error, 1)
	go func() { done <- g.Work(ctx) }()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if l := g.LiveFor(222); l != nil && l.View().Complete {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	l := g.LiveFor(222)
	if l == nil || !l.Followup || l.Job != 0 || l.Seq != 222 || l.View().ToolCount != 17 || !l.View().Done.IsZero() {
		t.Fatal("missing live handoff")
	}
	_, err = inspect.Exec("UPDATE job_clock SET due=unixepoch()-1 WHERE seq=222")
	must(err)
	var wire fakeUpdates
	edits := liveEdits{}
	edits.liveStep(ctx, g, &wire, db, owner, topics)
	for _, want := range []string{"작업 #222 · 백그라운드 후속 처리", "🔧 Bash × 17", "후속 검증을 진행합니다.", "⏱ 총"} {
		if !strings.Contains(wire.body, want) {
			t.Fatal(wire.body)
		}
	}
	if strings.Contains(wire.body, "secret-command") || l.Msg == 0 {
		t.Fatal("unsafe preview")
	}
	if _, err := db.TakeDelivery(); err != sql.ErrNoRows {
		t.Fatal("duplicate job heartbeat", err)
	}
	wrong := store.Delivery{Seq: 222, Job: 0, Scope: l.Scope, Source: l.Source, ProgressID: 1}
	if livePrefix(g, wrong) != "" || g.LiveFor(222) == nil {
		t.Fatal("progress consumed live preview")
	}
	must(os.WriteFile(filepath.Join(dir, "background-released"), nil, 0600))
	must(<-done)
	var sent store.Delivery
	var final int64
	must(g.Deliver(ctx, func(ctx context.Context, d store.Delivery) (int64, error) {
		id, err := sendResponse(ctx, g, &wire, d)
		sent, final = d, id
		if id == l.Msg || d.Job != 0 || d.Seq != 222 || wire.last.ProgressID != 0 || wire.last.Scope != parent.Scope || wire.last.Source != parent.Source {
			t.Fatal("wrong destination")
		}
		return id, err
	}))
	cleanProgress(ctx, db, &wire, sent, final)
	if len(wire.deleted) != 1 || wire.deleted[0] != l.Msg || wire.sends != 2 {
		t.Fatal("preview cleanup", wire.deleted)
	}
	var stored int64
	must(inspect.QueryRow("SELECT sent_id FROM outbox WHERE seq=222 AND state='sent'").Scan(&stored))
	if stored != final {
		t.Fatal("reply binding still points to preview")
	}
	for _, want := range []string{"🔧 Bash × 17", "⏱ 후속 처리", "도구 17회", "#222 done"} {
		if !strings.Contains(wire.body, want) {
			t.Fatal(wire.body)
		}
	}
	if g.LiveFor(222) != nil {
		t.Fatal("preview still active")
	}
}
