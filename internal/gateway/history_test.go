package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"testing"
	"time"
)

func TestHistoryNoReplay(t *testing.T) {
	base := t.TempDir()
	ctx := context.Background()
	manifest := filepath.Join(base, "manifest.json")
	dir := filepath.Join(base, "state")
	must(t, os.Mkdir(filepath.Join(base, "sessions"), 0700))
	p := policy()
	owner := telegram.Scope{Bot: p.Bot, Kind: "dm", Profile: "main", Chat: 42, Sender: 42, Workspace: "private", Access: "owner"}
	rule := telegram.Rule{Private: true, Users: map[int64]bool{42: true}, Admins: map[int64]bool{42: true}, Profile: "main", Workspace: "private", Access: "owner"}
	p.Chats[42] = rule
	key := "agent:main:telegram:dm:42"
	o := `{"platform":"telegram","chat_type":"dm","chat_id":"42","user_id":"42"}`
	entry := `{"origin":` + o + `,"session_id":"s"}`
	must(t, os.WriteFile(filepath.Join(base, "sessions/sessions.json"), []byte(`{"`+key+`":`+entry+`}`), 0600))
	b, e := json.Marshal(telegram.Manifest{Version: 1, Bot: p.Bot, ACL: true, Purpose: "history_lookup_only_not_authorization_or_send_targets", Routes: []telegram.Route{{Profile: "main", Chat: "42", Kind: "dm", Sender: "42", Legacy: "s"}}})
	must(t, e)
	must(t, os.WriteFile(manifest, b, 0600))
	h, e := sql.Open("sqlite", filepath.Join(base, "state.db"))
	must(t, e)
	defer h.Close()
	_, e = h.Exec(`CREATE TABLE gateway_routing(session_key,entry_json);CREATE TABLE sessions(id,source,chat_id,chat_type,thread_id,user_id,profile_name,session_key,origin_json,archived,hidden,auto_archived); CREATE TABLE messages(id INTEGER PRIMARY KEY,session_id,role,content,active,compacted,_compressed_summary,tool_call_id,tool_calls,tool_name,tool_call_uid,tool_call_uids,display_kind,finish_reason);
 INSERT INTO messages(session_id,role,content,active,compacted,_compressed_summary) VALUES('s','user','검증검색 원본발췌',1,0,0),('s','tool','검증검색 내부',1,0,0),('s','assistant','검증검색 password',1,0,0),('elsewhere','user','검증검색 이웃',1,0,0)`)
	must(t, e)
	_, e = h.Exec(`INSERT INTO gateway_routing VALUES(?,?)`, key, entry)
	must(t, e)
	_, e = h.Exec(`INSERT INTO sessions VALUES('s','telegram','42','dm','','42','default',?,?,0,0,0)`, key, o)
	must(t, e)
	db := fresh(t, dir)
	makeG := func() *Engine { return New(db, func() telegram.Policy { return p }, nil) }
	g := makeG()
	dm := func(id int64) telegram.Update {
		return telegram.Update{ID: id, Message: &telegram.Message{ID: id + 100, Chat: telegram.Chat{ID: 42, Type: "private"}, From: telegram.User{ID: 42}, Text: "/history 검증검색"}}
	}
	if _, e := g.Ingest(dm(1)); e != telegram.Denied {
		t.Fatal("opt-in")
	}
	must(t, g.AttachHistory(owner, base, manifest))
	if _, e := g.Ingest(update(2, "/history 검증검색")); e != telegram.Denied {
		t.Fatal("group")
	}
	input(t, g, dm(3))
	if !input(t, g, dm(3)).Duplicate || g.Work(ctx) != sql.ErrNoRows {
		t.Fatal("model or duplicate")
	}
	d := deliver(t, g, 203)
	if d.Scope != owner || d.Source != 103 || d.Body != "이전 DM 발췌 · 참고용\n질문 │ 검증검색 원본발췌" {
		t.Fatal("wrong output")
	}
	reject := func() {
		must(t, g.Deliver(ctx, func(context.Context, store.Delivery) (int64, error) { t.Fatal("sent"); return 0, nil }))
	}
	input(t, g, dm(4))
	delete(rule.Admins, 42)
	reject()
	rule.Admins[42] = true
	input(t, g, dm(5))
	p.BotID++
	reject()
	p.BotID--
	a := input(t, g, dm(6))
	ticket := g.history.pending[a.Seq]
	ticket.expires = time.Now().Add(-time.Minute)
	g.history.pending[a.Seq] = ticket
	reject()
	input(t, g, dm(7))
	stop := dm(8)
	stop.Message.Text = "/stop"
	input(t, g, stop)
	reject()
	deliver(t, g, 208)
	input(t, g, dm(9))
	g.Close()
	db.Close()
	db = fresh(t, dir)
	g = makeG()
	defer g.Close()
	must(t, g.AttachHistory(owner, base, manifest))
	reject()
	if !input(t, g, dm(9)).Duplicate || g.Work(ctx) != sql.ErrNoRows {
		t.Fatal("replay")
	}
	for _, name := range []string{"rolex.db", "rolex.db-wal"} {
		data, e := os.ReadFile(filepath.Join(dir, name))
		must(t, e)
		if strings.Contains(string(data), "검증검색") || strings.Contains(string(data), "원본발췌") {
			t.Fatal("persisted history")
		}
	}
}
