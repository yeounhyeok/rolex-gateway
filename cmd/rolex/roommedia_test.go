package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"rolex/internal/gateway"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"rolex/internal/tgwire"
	"strings"
	"testing"
	"time"
)

// A forwarded file that nobody addressed is kept, and a later tag that points
// at it gets the file back even though the first turn's copy is long gone.
func TestRoomFileSurvivesForward(t *testing.T) {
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
	send := func(from int, extra string) {
		seq++
		raw := fmt.Sprintf(`{"update_id":%d,"message":{"date":%d,"message_id":%d,"from":{"id":%d,"first_name":"a"},"chat":{"id":-11,"type":"supergroup","is_forum":true},"is_topic_message":true,"message_thread_id":7,%s}}`,
			seq, time.Now().Unix(), 500+seq, from, extra)
		var u tgwire.Incoming
		if json.Unmarshal([]byte(raw), &u) != nil {
			t.Fatal("bad fixture")
		}
		if err := q.accept(u, nil); err != nil {
			t.Fatal(err)
		}
	}
	const deck = `"document":{"file_id":"deck-id","file_name":"deck.pptx","file_size":7000000},"forward_origin":{"type":"hidden_user","sender_user_name":"원작성자"}`
	send(43, deck)
	if x, err := db.Claim(p); err != sql.ErrNoRows {
		t.Fatal("untagged forward must not start a turn", x, err)
	}
	id, kind, name, _, found, err := db.RecentMedia(-11, 7, 1<<40, 43, time.Now().Add(-time.Hour).Unix())
	if err != nil || !found || id != "deck-id" || kind != "file.pptx" || name != "deck.pptx" {
		t.Fatal("file reference not kept", id, kind, name, found, err)
	}
	send(43, `"text":"@hermes_rolex_bot 방금 덱 수정해줘"`)
	x, err := db.Claim(p)
	if err != nil || x.FileID != "deck-id" || x.FileType != "file.pptx" || !strings.Contains(x.Text, "다시 첨부") {
		t.Fatal("file not reattached", x, err)
	}
	if err = db.Finish(x, "ok", nil, true); err != nil {
		t.Fatal(err)
	}
	send(43, `"text":"@hermes_rolex_bot 안녕"`)
	if x, err = db.Claim(p); err != nil || x.FileID != "" {
		t.Fatal("plain tag must not attach", x, err)
	}
	if err = db.Finish(x, "ok", nil, true); err != nil {
		t.Fatal(err)
	}
	send(42, `"text":"@hermes_rolex_bot 그 파일 봐줘"`)
	if x, err = db.Claim(p); err != nil || x.FileID != "" {
		t.Fatal("another sender's file must not attach", x, err)
	}
}
