package legacy

import (
	"context"
	"encoding/json"
	"path/filepath"
	"rolex/internal/telegram"
	"testing"
)

func TestPriorAnswersStayInPersonalTopic(t *testing.T) {
	f := setup(t)
	topic := f.topic
	topic.Profile = "main"
	topic.Thread = 8
	f.Groups[topic] = true
	p := f.Policy()
	rule := p.Chats[topic.Chat]
	rule.Profile = "main"
	p.Chats[topic.Chat] = rule
	f.Policy = func() telegram.Policy { return p }
	k := "agent:main:telegram:group:-9:8"
	o := origin{Platform: "telegram", Kind: "group", Chat: "-9", Thread: "8", Sender: "42"}
	f.index[k] = map[string]any{"session_id": "topic8", "session_key": k, "origin": o}
	save(t, filepath.Join(f.Home, "sessions/sessions.json"), f.index)
	f.m.Routes = append(f.m.Routes, telegram.Route{Profile: "main", Chat: "-9", Thread: "8", Kind: "topic", Legacy: "topic8"})
	save(t, f.Manifest, f.m)
	b, _ := json.Marshal(f.index[k])
	raw, _ := json.Marshal(o)
	db := f.path("main")
	exec(t, db, "ALTER TABLE messages ADD COLUMN observed INTEGER DEFAULT 0")
	exec(t, db, "INSERT INTO gateway_routing VALUES(?,?)", k, string(b))
	exec(t, db, `INSERT INTO sessions VALUES('topic8','telegram','-9','group','8','42','default',?,?,0,0,0)`, k, string(raw))
	exec(t, db, `INSERT INTO messages(session_id,role,content,finish_reason) VALUES('private','assistant','orchid DM','stop'),('topic8','assistant','orchid ok','stop'),('topic8','assistant','orchid unfinished','tool_calls'),('topic8','user','orchid human','stop'),('topic8','tool','orchid command','stop')`)
	lookup := func() ([]string, error) { return f.PriorAnswers(context.Background(), topic, []string{"orchid"}) }
	if a, e := lookup(); e != nil || len(a) != 1 || a[0] != "orchid ok" {
		t.Fatal(a, e)
	}
	exec(t, db, "UPDATE sessions SET user_id='43' WHERE id='topic8'")
	if a, e := lookup(); e != telegram.Denied || len(a) > 0 {
		t.Fatal("failed to isolate session")
	}
}
