package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"rolex/internal/backend/claude"
	"rolex/internal/continuity"
	"rolex/internal/gateway"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"rolex/internal/tgwire"
	"strings"
	"testing"
	"time"
)

// No Telegram network requests. Real Sonnet with a synthetic owner, an empty
// memory directory, isolated SQLite and a mock delivery receipt.
func TestOptInDirectNative(t *testing.T) {
	if os.Getenv("ROLEX_E2E") != "yes" {
		t.SkipNow()
	}
	home, _ := os.UserHomeDir()
	dir := t.TempDir()
	root := filepath.Join(home, ".rolex")
	db, e := store.Open(filepath.Join(dir, "tmp"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pair, e := claude.EnrolledPair(ctx, root, filepath.Join(home, ".local/bin/claude"))
	if e != nil {
		t.Fatal(e)
	}
	cfg := relayConfig{Owner: 42, Group: -10, Research: -11, BotID: 100, Since: 1, Topics: []int64{1, 7}, Cutover: 2}
	p, owner, topics, e := cfg.scopes()
	if e != nil {
		t.Fatal(e)
	}
	persona, e := continuity.Persona(root, "persona.md")
	if e != nil {
		t.Fatal(e)
	}
	if e = os.Mkdir(filepath.Join(dir, "memories"), 0700); e != nil {
		t.Fatal(e)
	}
	for _, k := range []string{"USER.md", "MEMORY.md"} {
		if e = os.WriteFile(filepath.Join(dir, "memories", k), []byte("test fixture"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	profile := continuity.Profile{Owner: owner, Groups: topics, ForumDefault: true, Home: dir, Persona: persona + agentGuide}
	g, e := gateway.NewDualAgent(db, func() telegram.Policy { return p }, profile, pair, liveModel, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer g.Close()
	g.Download = func(context.Context, string) ([]byte, error) { return []byte("The code word is apricot"), nil }
	i := intake{cfg, db, g, func() {}}
	status := json.RawMessage(`{"update_id":7,"message":{"date":3,"message_id":80,"chat":{"id":42,"type":"private"},"from":{"id":42},"text":"/status"}}`)
	var su tgwire.Incoming
	if json.Unmarshal(status, &su) != nil || i.accept(su, status) != nil {
		t.Fatal("status intake")
	}
	if e = g.Deliver(ctx, func(_ context.Context, d store.Delivery) (int64, error) {
		if !strings.Contains(d.Body, "직접 수신") || !strings.Contains(d.Body, liveModel) {
			t.Fatal("status")
		}
		return 199, nil
	}); e != nil {
		t.Fatal(e)
	}
	for idx, raw := range []string{
		`{"update_id":8,"message":{"date":3,"message_id":81,"chat":{"id":-10,"is_forum":true,"type":"supergroup"},"message_thread_id":7,"is_topic_message":true,"from":{"id":42},"text":"Remember the word apricot. Reply apricot only, no tools.","reply_to_message":{"chat":{"id":-10},"message_id":7,"from":{"id":100,"is_bot":true}}}}`,
		`{"update_id":9,"message":{"date":4,"message_id":82,"chat":{"id":-10,"is_forum":true,"type":"supergroup"},"message_thread_id":7,"is_topic_message":true,"from":{"id":42},"text":"What was the word? Reply that English word only.","reply_to_message":{"date":3,"chat":{"id":-10},"message_thread_id":7,"is_topic_message":true,"message_id":200,"from":{"id":100,"is_bot":true}}}}`,
		`{"update_id":10,"message":{"date":5,"message_id":83,"chat":{"id":42,"type":"private"},"from":{"id":42},"document":{"file_id":"fixture","mime_type":"text/plain","file_size":24},"caption":"Print just the English code word from the attachment. No tools."}}`,
	} {
		var u tgwire.Incoming
		if json.Unmarshal([]byte(raw), &u) != nil {
			t.Fatal("decode")
		}
		if e = i.accept(u, []byte(raw)); e != nil {
			t.Fatal(e)
		}
		if e = g.Work(ctx); e != nil {
			t.Fatal(e)
		}
		ok := false
		e = g.Deliver(ctx, func(_ context.Context, d store.Delivery) (int64, error) {
			ok = strings.Contains(strings.ToLower(d.Body), "apricot") && d.Source == int64(81+idx) && d.Scope.Chat == u.ChatID()
			return int64(200 + idx), nil
		})
		if e != nil || !ok {
			t.Fatal(fmt.Sprintf("mock receipt failed, turn %d", idx))
		}
		t.Log("verified turn", idx+1)
	}
}
