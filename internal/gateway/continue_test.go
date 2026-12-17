package gateway

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"testing"
)

func TestNumberedContinue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	db := fresh(t, path)
	ctx := context.Background()
	var turns []store.Turn
	p := policy()
	p.Chats[-20].Admins[43] = true
	setup := func() *Engine {
		g := New(db, func() telegram.Policy { return p }, func(x store.Turn) (session.Stream, error) { turns = append(turns, x); return stub{}, nil })
		g.live = map[int64]*Live{}
		return g
	}
	g := setup()
	job := input(t, g, update(1, "/job original")).Job
	next := fmt.Sprintf("/continue #%d 이어서 검사", job)
	must(t, g.Work(ctx))
	if l := g.LiveFor(job); l == nil || l.Job != job || l.Followup {
		t.Fatal("missing /job preview")
	}
	if input(t, g, update(2, next)).Job != 0 {
		t.Fatal("unconfirmed delivery")
	}
	deliver(t, g, 201)
	deliver(t, g, 202)
	g.Close()
	db.Close()
	db = fresh(t, path)
	g = setup()
	defer g.Close()
	for _, v := range []string{"/continue 1", "/continue #0 test", "/continue 1 /job again", "/continue -1 test"} {
		if _, e := g.Ingest(update(3, v)); e != telegram.Denied {
			t.Fatal(v)
		}
	}
	other := update(4, next)
	other.Message.Thread = 8
	otherUser := update(5, next)
	otherUser.Message.From.ID = 43
	for _, u := range []telegram.Update{other, otherUser} {
		if input(t, g, u).Job != 0 || g.Work(ctx) != sql.ErrNoRows {
			t.Fatal("scope")
		}
		d := deliver(t, g, u.ID+200)
		if d.Scope.Thread != u.Message.Thread || d.Scope.Sender != u.Message.From.ID || strings.Contains(d.Body, "original") {
			t.Fatal("leak")
		}
	}
	if input(t, g, update(6, next)).Job != job || !input(t, g, update(6, next)).Duplicate || input(t, g, update(7, next)).Job != 0 {
		t.Fatal("queue and replay")
	}
	must(t, g.WorkLane(ctx, store.Jobs))
	d := deliver(t, g, 206)
	if l := g.LiveFor(d.Seq); l == nil || l.Job != job || l.Seq == job || l.Followup || l.View().Done.IsZero() {
		t.Fatal("missing separate /continue preview")
	}
	deliver(t, g, 207)
	if !strings.Contains(d.Body, "이어서 검사") || len(turns) != 2 || turns[0].Native != turns[1].Native || !turns[1].Resume || turns[1].Job != job || turns[1].Text != "이어서 검사" {
		t.Fatal("wrong generation")
	}
	u := update(8, "후속")
	u.Message.Reply = &telegram.Message{Chat: u.Message.Chat, ID: 206, Topic: true, Thread: 7, From: telegram.User{ID: 11, Bot: true}}
	if input(t, g, u).Job != job {
		t.Fatal("reply binding")
	}
	claimed, e := db.Claim(p)
	must(t, e)
	must(t, db.Finish(claimed, "", nil, false))
	deliver(t, g, 208)
	if input(t, g, update(9, next)).Job != 0 {
		t.Fatal("reopened uncertain job")
	}
	deliver(t, g, 209)
	u.ID = 10
	input(t, g, u)
	must(t, g.Work(ctx))
	d = deliver(t, g, 210)
	if !strings.Contains(d.Body, "이어갈 수") || len(turns) != 2 || g.Work(ctx) != sql.ErrNoRows {
		t.Fatal("old reply reopened job")
	}
}
