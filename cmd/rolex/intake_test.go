package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"rolex/internal/backend/claude"
	"rolex/internal/gateway"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"rolex/internal/tgwire"
	"rolex/internal/worker"
	"strings"
	"testing"
	"time"
)

type parallel struct {
	thread  int64
	started chan int64
}

func (s parallel) Close() {}
func (s parallel) Send(ctx context.Context, text string, d func(string)) (claude.Result, error) {
	s.started <- s.thread
	<-ctx.Done()
	return claude.Result{}, ctx.Err()
}
func TestDirectIngress(t *testing.T) {
	cfg := relayConfig{Owner: 42, Group: -10, Research: -11, BotID: 100, Since: 1, Topics: []int64{1, 7}, Cutover: 2}
	p, _, _, _ := cfg.scopes()
	db, e := store.Open(filepath.Join(t.TempDir(), "state"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	started := make(chan int64, 3)
	g := gateway.New(db, func() telegram.Policy { return p }, func(v store.Turn) (session.Stream, error) { return parallel{v.Scope.Thread, started}, nil })
	defer g.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	wake, wait := worker.Direct(ctx, g)
	defer func() { cancel(); wait() }()
	i := intake{cfg, db, g, wake}
	send := func(uid, owner, thread int64, text string) {
		raw := json.RawMessage(fmt.Sprintf(`{"update_id":%d,"message":{"message_id":%d,"date":4,"chat":{"id":-10,"is_forum":true,"type":"supergroup"},"is_topic_message":true,"message_thread_id":%d,"from":{"id":%d},"text":%q,"reply_to_message":{"chat":{"id":-10},"message_id":%d,"from":{"id":100,"is_bot":true}}}}`, uid, uid+100, thread, owner, text, thread))
		var u tgwire.Incoming
		if json.Unmarshal(raw, &u) != nil || i.accept(u, raw) != nil {
			t.Fatal("admission")
		}
	}
	send(1, 43, 7, "other")
	send(2, 42, 7, "/help")
	send(2, 42, 7, "/help")
	d, e := db.TakeDelivery()
	if e != nil || !strings.Contains(d.Body, "ROLEX") {
		t.Fatal("help", e)
	}
	if _, e = db.TakeDelivery(); e == nil {
		t.Fatal("duplicate")
	}
	send(3, 42, 7, "chat")
	send(4, 42, 8, "parallel")
	seen := map[int64]bool{}
	for len(seen) < 2 {
		select {
		case n := <-started:
			seen[n] = true
		case <-ctx.Done():
			t.Fatal("chat lanes blocked")
		}
	}
	if !seen[7] || !seen[8] {
		t.Fatal("wrong scope")
	}
	send(5, 42, 7, "/queue waiting")
	send(6, 42, 7, "@"+relayName+" /now")
	select {
	case n := <-started:
		if n != 7 {
			t.Fatal("wrong thread interrupted")
		}
	case <-ctx.Done():
		t.Fatal("command failed to release waiting message")
	}
}

func TestPeerProgressAndFinalEdit(t *testing.T) {
	m := telegram.Message{ID: 88, From: telegram.User{Bot: true}, Reply: &telegram.Message{ID: 22, From: telegram.User{ID: 100, Bot: true}}}
	for _, tc := range []struct {
		text string
		skip bool
	}{
		{"⏳ 작업 중 · 1분 안\n· 명령 실행 · 학교 GPU 상태 확인", true},
		{"진행 중", true}, {"@" + relayName + " ⏳ 작업 중 · 1분", true},
		{"@" + relayName + " 결과입니다", false}, {"/status@" + relayName, false},
	} {
		m.Text = tc.text
		if ignorePeerUpdate(m, 100) != tc.skip {
			t.Errorf("unexpected peer handling %q", m.Text)
		}
	}
	m.From.Bot = false
	m.Text = "⏳ 작업 중 이게 뭐야"
	if ignorePeerUpdate(m, 100) {
		t.Fatal("human reply dropped")
	}
}

func TestObserveBotReplyIfMissing(t *testing.T) {
	now := time.Now().Unix()
	cfg := relayConfig{Owner: 42, Group: -10, Research: -11, BotID: 100, Since: now - 100, Topics: []int64{470}, Cutover: now - 100}
	p, _, _, _ := cfg.scopes()
	db, e := store.Open(filepath.Join(t.TempDir(), "state"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	g := gateway.New(db, func() telegram.Policy { return p }, nil)
	defer g.Close()
	i := intake{cfg, db, g, func() {}}
	send := func(uid, mid, replyID int64, replyText string) {
		raw := json.RawMessage(fmt.Sprintf(`{"update_id":%d,"message":{"message_id":%d,"date":%d,"chat":{"id":-11,"is_forum":true,"type":"supergroup"},"is_topic_message":true,"message_thread_id":470,"from":{"id":42,"first_name":"운혁"},"text":"@%s 이거 어때","reply_to_message":{"chat":{"id":-11},"message_id":%d,"date":%d,"is_topic_message":true,"message_thread_id":470,"from":{"id":100,"is_bot":true,"first_name":"ROLEX"},"text":%q}}}`,
			uid, mid, now, relayName, replyID, now-10, replyText))
		var u tgwire.Incoming
		if err := json.Unmarshal(raw, &u); err != nil {
			t.Fatal(err)
		}
		if err := i.accept(u, raw); err != nil {
			t.Fatal(err)
		}
	}
	// Missing bot message gets cached from Telegram's reply_to_message payload.
	send(1, 200, 150, "#1119 done · fallback body")
	// Existing bot message body must not be overwritten by Telegram preview text.
	if err := db.Observe(-11, 470, 151, now-5, 0, "ROLEX", "original stored body"); err != nil {
		t.Fatal(err)
	}
	send(2, 201, 151, "truncated preview with footer")

	turn := store.Turn{Scope: telegram.Scope{Chat: -11, Kind: "topic", Thread: 470, Access: "research-owner"}, Source: 200}
	got, err := db.TopicContext(&turn, nil, false)
	if err != nil || !strings.Contains(got, "#1119 done · fallback body") || !strings.Contains(got, `"ROLEX"`) {
		t.Fatalf("missing bot reply fallback: %q err=%v", got, err)
	}
	turn2 := store.Turn{Scope: turn.Scope, Source: 201}
	got2, err := db.TopicContext(&turn2, nil, false)
	if err != nil || !strings.Contains(got2, "original stored body") || strings.Contains(got2, "truncated preview") {
		t.Fatalf("existing bot reply overwritten: %q err=%v", got2, err)
	}
}
