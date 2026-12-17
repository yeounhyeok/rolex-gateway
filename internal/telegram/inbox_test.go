package telegram

import "testing"

func TestAdmission(t *testing.T) {
	rule := Rule{Profile: "shared", Access: "read", Workspace: "w", Members: true, Admins: map[int64]bool{42: true}}
	p := Policy{Bot: "demo_bot", BotID: 10, Chats: map[int64]Rule{-20: rule, -21: rule}}
	m := &Message{ID: 9, Chat: Chat{ID: -20, Type: "supergroup", Forum: true}, From: User{ID: 42}, Thread: 7, Topic: true, Text: "hello"}
	u := Update{ID: 1, Message: m}
	if _, e := p.Admit(u); e == nil {
		t.Fatal("no mention")
	}
	m.Text = "✨🚀 @demo_bot"
	m.Entities = []Entity{{Type: "mention", Offset: 4, Length: 9}}
	a, e := p.Admit(u)
	if e != nil || a.Scope.Destination()["message_thread_id"] != int64(7) {
		t.Fatal(a, e)
	}
	m.Chat.ID = -21
	b, e := p.Admit(u)
	if e != nil || a.Scope.Key() == b.Scope.Key() {
		t.Fatal("collision")
	}
	m.Topic = false
	m.Thread = 88
	g, e := p.Admit(u)
	if e != nil || g.Scope.Thread != 1 || len(g.Scope.Destination()) != 1 {
		t.Fatal(g, e)
	}
	m.Chat.Forum = false
	s, e := p.Admit(u)
	if e != nil || s.Scope.Kind != "sender" {
		t.Fatal(s, e)
	}
	m.From.ID = 43
	m.Text = "/new"
	if _, e = p.Admit(u); e == nil {
		t.Fatal("member admin")
	}
	m.From.ID = 42
	m.Text = "/stop@other_bot"
	if _, e = p.Admit(u); e == nil {
		t.Fatal("other bot")
	}
	m.Text = "/job@demo_bot hello"
	m.Chat.ID = -30
	if _, e = p.Admit(u); e == nil {
		t.Fatal("unknown chat")
	}
}
