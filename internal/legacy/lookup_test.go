package legacy

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"rolex/internal/telegram"
)

const schema = `CREATE TABLE gateway_routing(session_key TEXT PRIMARY KEY, entry_json TEXT);
CREATE TABLE sessions(id TEXT PRIMARY KEY, source TEXT, chat_id TEXT, chat_type TEXT, thread_id TEXT,
 user_id TEXT, profile_name TEXT, session_key TEXT, origin_json TEXT, archived INTEGER DEFAULT 0, hidden INTEGER DEFAULT 0, auto_archived INTEGER DEFAULT 0);
CREATE TABLE messages(id INTEGER PRIMARY KEY, session_id TEXT, role TEXT, content TEXT,
 active INTEGER DEFAULT 1, compacted INTEGER DEFAULT 0, _compressed_summary INTEGER DEFAULT 0,
 tool_call_id TEXT, tool_calls TEXT, tool_name TEXT, tool_call_uid TEXT, tool_call_uids TEXT,
 display_kind TEXT, finish_reason TEXT, reasoning TEXT);`

func exec(t *testing.T, path, query string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func save(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil || os.WriteFile(path, data, 0600) != nil {
		t.Fatal("fixture write failed")
	}
}

type fixture struct {
	Reader
	group, topic telegram.Scope
	m            telegram.Manifest
	index        map[string]any
}

func setup(t *testing.T) fixture {
	t.Helper()
	home := t.TempDir()
	for _, dir := range []string{"sessions", "profiles/team"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	dm := telegram.Scope{Bot: "testbot", Sender: 42, Chat: 42, Profile: "main", Kind: "dm", Workspace: "home", Access: "v1"}
	group := telegram.Scope{Bot: dm.Bot, Sender: 42, Chat: -9, Profile: "team", Kind: "sender", Workspace: "work", Access: "v2"}
	topic := group
	topic.Kind, topic.Thread = "topic", 1
	policy := telegram.Policy{Bot: dm.Bot, BotID: 17, Chats: map[int64]telegram.Rule{
		42: {Private: true, Users: map[int64]bool{42: true}, Profile: dm.Profile, Workspace: dm.Workspace, Access: dm.Access},
		-9: {Members: true, Profile: group.Profile, Workspace: group.Workspace, Access: group.Access},
	}}
	f := fixture{Reader: Reader{Home: home, Owner: dm, Manifest: filepath.Join(home, "manifest.json"),
		Policy: func() telegram.Policy { return policy }, Groups: map[telegram.Scope]bool{group: true, topic: true}},
		group: group, topic: topic, index: map[string]any{}}
	f.m = telegram.Manifest{Version: 1, Bot: dm.Bot, ACL: true, Purpose: "history_lookup_only_not_authorization_or_send_targets",
		Routes: []telegram.Route{
			{Profile: "main", Chat: "42", Kind: "dm", Sender: "42", Legacy: "private"},
			{Profile: "team", Chat: "-9", Kind: "sender", Sender: "42", Legacy: "group"},
			{Profile: "team", Chat: "-9", Kind: "topic", Thread: "1", Legacy: "general"},
		}}
	exec(t, f.path("main"), schema)
	exec(t, f.path("team"), schema)
	for _, r := range f.m.Routes {
		kind, label := "group", r.Profile
		if r.Kind == "dm" {
			kind, label = "dm", "default"
		}
		key := map[string]string{"private": "agent:main:telegram:dm:42", "group": "agent:team:telegram:group:-9:42", "general": "agent:team:telegram:group:-9:1:42"}[r.Legacy]
		o := origin{Platform: "telegram", Chat: r.Chat, Kind: kind, Thread: r.Thread, Sender: "42", Profile: r.Profile}
		f.index[key] = map[string]any{"session_id": r.Legacy, "origin": o}
		entry, _ := json.Marshal(f.index[key])
		raw, _ := json.Marshal(o)
		exec(t, f.path("main"), `INSERT INTO gateway_routing VALUES(?,?)`, key, string(entry))
		exec(t, f.path(r.Profile), `INSERT INTO sessions VALUES(?,'telegram',?,?,?,?,?,?,?,0,0,0)`, r.Legacy, r.Chat, kind, r.Thread, "42", label, key, string(raw))
		exec(t, f.path(r.Profile), `INSERT INTO messages(session_id,role,content) VALUES(?,'user',?)`, r.Legacy, "match\n"+r.Legacy)
	}
	save(t, f.Manifest, f.m)
	save(t, filepath.Join(home, "sessions/sessions.json"), f.index)
	return f
}

func denied(t *testing.T, r Reader, s telegram.Scope, q string) {
	t.Helper()
	got, err := r.Lookup(context.Background(), s, q)
	if err != telegram.Denied || got != nil {
		t.Fatal("expected closed denial with no excerpts")
	}
}

func TestExactRoute(t *testing.T) {
	f := setup(t)
	for s, want := range map[telegram.Scope]string{f.Owner: "private", f.group: "group", f.topic: "general"} {
		got, err := f.Lookup(context.Background(), s, "  MaTch  ")
		if err != nil || len(got) != 1 || got[0] != (Excerpt{Role: "user", Text: "match " + want}) {
			t.Fatal("wrong route or text normalization", err)
		}
	}
	for _, q := range []string{"", " \t", "*%_", "a", "bad\x00", strings.Repeat("x", 81)} {
		denied(t, f.Reader, f.Owner, q)
	}
	for _, q := range []string{"match%", "' OR 1=1 --", "unrelated"} {
		got, err := f.Lookup(context.Background(), f.Owner, q)
		if err != nil || len(got) != 0 {
			t.Fatal("query was not literal")
		}
	}
}

func TestScopeAndACL(t *testing.T) {
	f := setup(t)
	for _, change := range []func(*telegram.Scope){
		func(s *telegram.Scope) { s.Sender++ }, func(s *telegram.Scope) { s.Bot += "2" },
		func(s *telegram.Scope) { s.Profile = "other" }, func(s *telegram.Scope) { s.Chat++ },
		func(s *telegram.Scope) { s.Thread++ }, func(s *telegram.Scope) { s.Kind = "other" },
		func(s *telegram.Scope) { s.Workspace += "2" }, func(s *telegram.Scope) { s.Access += "2" },
	} {
		for _, s := range []telegram.Scope{f.Owner, f.topic, f.group} {
			change(&s)
			denied(t, f.Reader, s, "match")
		}
	}
	other := f.topic
	other.Sender++
	f.Groups[other] = true // Even an allowed member is not the configured owner.
	denied(t, f.Reader, other, "match")
	other = f.topic
	other.Thread = 2
	f.Groups[other] = true
	denied(t, f.Reader, other, "match")
	delete(f.Groups, f.group)
	denied(t, f.Reader, f.group, "match")
	p := f.Policy()
	calls := 0
	f.Policy = func() telegram.Policy {
		calls++
		if calls == 1 {
			return p
		}
		return telegram.Policy{}
	}
	denied(t, f.Reader, f.topic, "match")
	if calls != 2 {
		t.Fatal("missing ACL recheck")
	}
	f.Policy = nil
	denied(t, f.Reader, f.Owner, "match")
}

func TestAuditAndCanonicalMismatch(t *testing.T) {
	for name, mutate := range map[string]func(*testing.T, fixture){
		"bot": func(t *testing.T, f fixture) { f.m.Bot = "other"; save(t, f.Manifest, f.m) },
		"acl": func(t *testing.T, f fixture) { f.m.ACL = false; save(t, f.Manifest, f.m) },
		"duplicate": func(t *testing.T, f fixture) {
			f.m.Routes = append(f.m.Routes, f.m.Routes[2])
			save(t, f.Manifest, f.m)
		},
		"unrelated stale route": func(t *testing.T, f fixture) { exec(t, f.path("main"), `DELETE FROM sessions`) },
		"archived":              func(t *testing.T, f fixture) { exec(t, f.path("team"), `UPDATE sessions SET archived=1`) },
		"hidden":                func(t *testing.T, f fixture) { exec(t, f.path("team"), `UPDATE sessions SET hidden=1`) },
		"auto archived":         func(t *testing.T, f fixture) { exec(t, f.path("team"), `UPDATE sessions SET auto_archived=1`) },
		"missing origin":        func(t *testing.T, f fixture) { exec(t, f.path("team"), `UPDATE sessions SET origin_json=NULL`) },
		"session label":         func(t *testing.T, f fixture) { exec(t, f.path("team"), `UPDATE sessions SET profile_name='other'`) },
		"session key":           func(t *testing.T, f fixture) { exec(t, f.path("team"), `UPDATE sessions SET session_key='wrong'`) },
		"session thread": func(t *testing.T, f fixture) {
			exec(t, f.path("team"), `UPDATE sessions SET thread_id='2' WHERE id='general'`)
		},
		"origin": func(t *testing.T, f fixture) { exec(t, f.path("team"), `UPDATE sessions SET origin_json='{}'`) },
		"index origin": func(t *testing.T, f fixture) {
			f.index["agent:team:telegram:group:-9:1:42"] = map[string]string{"session_id": "general"}
			save(t, filepath.Join(f.Home, "sessions/sessions.json"), f.index)
		},
		"shared topic": func(t *testing.T, f fixture) {
			const old, shared = "agent:team:telegram:group:-9:1:42", "agent:team:telegram:group:-9:1"
			f.index[shared] = f.index[old]
			delete(f.index, old)
			save(t, filepath.Join(f.Home, "sessions/sessions.json"), f.index)
			exec(t, f.path("main"), `UPDATE gateway_routing SET session_key=? WHERE session_key=?`, shared, old)
			exec(t, f.path("team"), `UPDATE sessions SET session_key=? WHERE id='general'`, shared)
			if _, err := telegram.Audit(f.Home, f.Manifest, f.Owner.Bot); err != nil {
				t.Fatal("invalid shared topic fixture", err)
			}
		},
		"topic owned by someone else": func(t *testing.T, f fixture) {
			// Audit accepts an unscoped topic sender; Lookup must independently pin the owner.
			key := "agent:team:telegram:group:-9:1:42"
			o := origin{Platform: "telegram", Kind: "group", Chat: "-9", Thread: "1", Sender: "99"}
			f.index[key] = map[string]any{"session_id": "general", "origin": o}
			entry, _ := json.Marshal(f.index[key])
			raw, _ := json.Marshal(o)
			save(t, filepath.Join(f.Home, "sessions/sessions.json"), f.index)
			exec(t, f.path("main"), `UPDATE gateway_routing SET entry_json=? WHERE session_key=?`, string(entry), key)
			exec(t, f.path("team"), `UPDATE sessions SET user_id='99', origin_json=? WHERE id='general'`, string(raw))
			if _, err := telegram.Audit(f.Home, f.Manifest, f.Owner.Bot); err != nil {
				t.Fatal("invalid test fixture", err)
			}
		},
		"missing messages": func(t *testing.T, f fixture) { exec(t, f.path("team"), `DROP TABLE messages`) },
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			mutate(t, f)
			denied(t, f.Reader, f.topic, "match")
		})
	}
}

func TestBoundedSanitizedOnly(t *testing.T) {
	f := setup(t)
	path := f.path("main")
	exec(t, path, `INSERT INTO messages(session_id,role,content) VALUES
	('private','assistant','match two'),('private','user','match three'),('private','assistant',?),
	('private','system','match'),('private','tool','match'),('private','function','match'),
	('private','assistant','match api_key=example'),('private','user','match [/reference]'),
	('private','user','match <tool_result>'),('private','user','match ' || char(27)),
	('private','user','match ' || char(8238)),('private','assistant',?),('foreign','user','match')`,
		strings.Repeat("한", 300)+"match four", "match "+strings.Repeat("한", 3000))
	for _, field := range []string{"tool_calls", "tool_call_id", "tool_name", "tool_call_uid", "tool_call_uids", "display_kind", "finish_reason", "compacted", "_compressed_summary"} {
		exec(t, path, `INSERT INTO messages(session_id,role,content,`+field+`) VALUES('private','assistant','match',1)`)
	}
	exec(t, path, `INSERT INTO messages(session_id,role,content,active,reasoning) VALUES('private','assistant','match',0,NULL),('private','assistant','other',1,'match')`)
	got, err := f.Lookup(context.Background(), f.Owner, "match")
	if err != nil || len(got) != 3 || got[0].Role != "assistant" || !utf8.ValidString(got[0].Text) ||
		utf8.RuneCountInString(got[0].Text) != 240 || !strings.HasSuffix(got[0].Text, "match four") ||
		got[1].Text != "match three" || got[2].Text != "match two" {
		t.Fatal("filter, order or clipping failed", err)
	}
	data, err := json.Marshal(got)
	if err != nil || strings.Contains(string(data)+fmt.Sprint(got)+fmt.Sprintf("%#v", got), "match") {
		t.Fatal("report leaked excerpt")
	}
	exec(t, path, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<64)
	INSERT INTO messages(session_id,role,content) SELECT 'private','tool','match' FROM n`)
	got, err = f.Lookup(context.Background(), f.Owner, "match")
	if err != nil || len(got) != 0 {
		t.Fatal("looked beyond candidate budget")
	}
}

func TestReadOnly(t *testing.T) {
	f := setup(t)
	path := f.path("team")
	db, err := open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var flag int
	if db.QueryRow(`PRAGMA query_only`).Scan(&flag) != nil || flag != 1 {
		t.Fatal("missing query_only")
	}
	if _, err := db.Exec(`PRAGMA query_only=OFF`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM messages`); err == nil {
		t.Fatal("connection is writable")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".bak"); err != nil {
		t.Fatal(err)
	}
	denied(t, f.Reader, f.topic, "match")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("created database")
	}
	if err := os.Symlink(path+".bak", path); err != nil {
		t.Fatal(err)
	}
	denied(t, f.Reader, f.topic, "match")
}
