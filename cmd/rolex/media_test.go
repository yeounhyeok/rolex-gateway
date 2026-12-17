package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"rolex/internal/gateway"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"rolex/internal/tgwire"
	"strings"
	"testing"
)

func TestMediaAllChats(t *testing.T) {
	cfg := relayConfig{Owner: 42, Group: -10, Research: -11, BotID: 100, Since: 1, Topics: []int64{1, 7}, Cutover: 2, ResearchMembers: map[int64]bool{43: false}}
	p, _, _, e := cfg.scopes()
	if e != nil {
		t.Fatal(e)
	}
	db, e := store.Open(filepath.Join(t.TempDir(), "db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	g := gateway.New(db, func() telegram.Policy { return p }, func(t store.Turn) (session.Stream, error) { panic("should not call provider") })
	defer g.Close()
	q := intake{cfg, db, g, func() {}}
	var seq int
	send := func(chat, from int, extra string) {
		seq++
		room := fmt.Sprintf(`"chat":{"id":%d,"type":"supergroup","is_forum":true},"is_topic_message":true,"message_thread_id":7`, chat)
		if chat > 0 {
			room = `"chat":{"id":42,"type":"private"}`
		}
		raw := fmt.Sprintf(`{"update_id":%d,"message":{"date":100,"message_id":%d,"from":{"id":%d},%s,%s}}`, seq, 200+seq, from, room, extra)
		var u tgwire.Incoming
		if json.Unmarshal([]byte(raw), &u) != nil {
			t.Fatal("bad fixture")
		}
		if err := q.accept(u, nil); err != nil {
			t.Fatal(err)
		}
	}
	check := func(kind string) {
		x, err := db.Claim(p)
		if kind == "ignore" {
			if err != sql.ErrNoRows {
				t.Fatal("unexpected turn", x, err)
			}
			return
		}
		if err != nil || x.Command != "" || x.FileType != kind || x.FileID == "" {
			t.Fatal(x, err)
		}
		if err = db.Finish(x, "ok", nil, true); err != nil {
			t.Fatal(err)
		}
	}
	const voice = `"voice":{"file_id":"audio","file_size":200}`
	send(42, 42, voice)
	check("voice")
	send(-10, 42, voice)
	check("voice")
	send(-10, 43, voice)
	check("ignore")
	send(-11, 43, voice)
	check("ignore")
	send(-11, 43, voice+`,"caption":"@hermes_rolex_bot 확인"`)
	check("voice")
	send(-10, 42, voice+`,"forward_origin":{"type":"user"},"caption":"/stop"`)
	check("audio")
	send(-10, 42, `"text":"들어봐","reply_to_message":{"message_id":9,"chat":{"id":-10},"message_thread_id":7,"is_topic_message":true,`+voice+`}`)
	check("audio")
	send(-11, 43, `"text":"@hermes_rolex_bot 요약","reply_to_message":{"message_id":9,"chat":{"id":-11},"message_thread_id":7,"is_topic_message":true,`+voice+`}`)
	check("audio")
	send(-10, 42, `"video_note":{"file_id":"v"}`)
	check("video")
	send(-10, 42, `"document":{"file_id":"d","file_name":"../report.xlsx"}`)
	check("file.xlsx")
	send(-10, 42, `"audio":{"file_id":"a","file_size":7000000}`)
	check("audio")
	send(-10, 42, `"sticker":{"file_id":"s"}`)
	check("image")
	send(-10, 42, `"document":{"file_id":"d","file_name":"audio.m4a"}`)
	check("audio")
	send(-10, 42, `"voice":{"file_id":"a","file_size":21000000}`)
	check("ignore")
	m := telegram.Message{ID: 7, Chat: telegram.Chat{ID: -10}, Topic: true, Thread: 6, Text: "ok", Reply: &telegram.Message{ID: 4, Chat: telegram.Chat{ID: -10}, Topic: true, Thread: 5, Voice: &telegram.File{ID: "bad"}}}
	prepareMedia(&m, false)
	if m.FileID != "" {
		t.Fatal("cross topic")
	}
}

type fakeUpload struct{ called int }

func (f *fakeUpload) Upload(_ context.Context, d store.Delivery, dir *os.Root, name string) error {
	f.called++
	if b, e := dir.ReadFile(name); e != nil || string(b) != "data" || d.Source != 3 {
		return telegram.Denied
	}
	return nil
}
func TestExportAudience(t *testing.T) {
	base := t.TempDir()
	for _, allow := range []bool{true, false} {
		d := store.Delivery{Seq: 5, Export: "5-test", Source: 3, Body: "ok"}
		path := filepath.Join(base, "outgoing", d.Export)
		if os.MkdirAll(path, 0700) != nil || os.WriteFile(filepath.Join(path, "a"), []byte("data"), 0600) != nil {
			t.Fatal("fixture")
		}
		var w fakeUpload
		sendExports(context.Background(), base, &d, &w, func(context.Context, telegram.Scope) bool { return allow })
		if (w.called == 1) != allow || strings.Contains(d.Body, "전송 확인") == allow {
			t.Fatal("incorrect delivery", d.Body)
		}
	}
}
