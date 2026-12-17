package tgwire

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"rolex/internal/gateway"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"rolex/internal/worker"
	"sync/atomic"
	"testing"
)

func TestDurableDenialBetweenPollAndWorker(t *testing.T) {
	ctx := bounded(t)
	dir, e := os.MkdirTemp("", "rw-")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(dir)
	wc := worker.Client{Path: filepath.Join(dir, "worker.sock")}
	var sends atomic.Int32
	const batch = `{"ok":true,"result":[{"update_id":11,"message":{"message_id":111,"from":{"id":43},"chat":{"id":-20,"type":"supergroup","is_forum":true},"is_topic_message":true,"message_thread_id":7,"text":"/jobs"}},{"update_id":12,"message":{"message_id":112,"from":{"id":42},"chat":{"id":-20,"type":"supergroup","is_forum":true},"is_topic_message":true,"message_thread_id":7,"text":"아까 그거 어디까지 됐어요?"}}]}`
	handler := func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bot" + fakeToken + "/getUpdates":
			checkPoll(t, r, 0)
			fmt.Fprint(w, batch)
		case "/bot" + fakeToken + "/sendMessage":
			sends.Add(1)
			var d struct {
				Thread int64 `json:"message_thread_id"`
				Chat   int64 `json:"chat_id"`
				Reply  struct {
					ID int64 `json:"message_id"`
				} `json:"reply_parameters"`
			}
			if json.NewDecoder(r.Body).Decode(&d) != nil || d.Thread != 7 || d.Chat != -20 || d.Reply.ID != 112 {
				t.Error("wrong destination")
			}
			fmt.Fprint(w, `{"ok":true,"result":{"message_id":203,"chat":{"id":-20},"message_thread_id":7,"reply_to_message":{"message_id":112}}}`)
		default:
			t.Error("unexpected call")
		}
	}
	ingest := func(u telegram.Update) (store.Action, error) { return wc.ConsumeContext(ctx, u) }
	c := local(t, handler)
	if n, e := c.PollOnce(ctx, ingest); n != 0 || !errors.Is(e, worker.ErrLink) || c.offset != 0 {
		t.Fatal("lost update during outage")
	}
	run := func(restart bool) {
		db, e := store.Open(dir)
		if e != nil {
			t.Fatal(e)
		}
		defer db.Close()
		policy := func() telegram.Policy {
			return telegram.Policy{Bot: "test_bot", BotID: 11, Chats: map[int64]telegram.Rule{-20: {Profile: "main", Workspace: "w", Access: "chat", Free: true, Members: true, Admins: map[int64]bool{42: true, 43: restart}}}}
		}
		g := gateway.New(db, policy, nil)
		defer g.Close()
		child, stop := context.WithCancel(ctx)
		defer stop()
		ready := make(chan struct{})
		done := make(chan error, 1)
		go func() { done <- worker.Serve(child, dir, g, ready) }()
		select {
		case <-ready:
		case e := <-done:
			t.Fatal(e)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		defer func() {
			stop()
			if e := <-done; e != nil {
				t.Error(e)
			}
		}()
		if restart {
			c = local(t, handler)
		}
		if n, e := c.PollOnce(ctx, ingest); n != 2 || e != nil || c.offset != 13 {
			t.Fatal(n, e, c.offset)
		}
		if !restart {
			if e = wc.Deliver(ctx, c.Send); e != nil {
				t.Fatal(e)
			}
		}
		if e = wc.Deliver(ctx, c.Send); !errors.Is(e, sql.ErrNoRows) {
			t.Fatal("extra delivery", e)
		}
	}
	run(false)
	run(true)
	if sends.Load() != 1 {
		t.Fatal(sends.Load())
	}
	db, e := sql.Open("sqlite", "file:"+filepath.Join(dir, "rolex.db")+"?mode=ro")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	var n int
	if e = db.QueryRow(`select count(*) from inbox where uid=11 and state='ignored' and cmd='' and body='' and scope='' and src=0`).Scan(&n); e != nil || n != 1 {
		t.Fatal("denied update persisted with private fields", e)
	}
}
