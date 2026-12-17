package telegram

import "testing"

func TestResearchTagFormats(t *testing.T) {
	for _, c := range []struct {
		text   string
		entity Entity
		yes    bool
	}{
		{"🚀 @DeMo_Bot!", Entity{Type: "mention", Offset: 3, Length: 9}, true},
		{"@demo_bot님 확인", Entity{}, true},
		{"email@demo_bot", Entity{}, false},
		{"@demo_bot_v2", Entity{}, false},
		{"@demo_bot", Entity{Type: "code", Length: 9}, false},
		{"ROLEX", Entity{Type: "text_mention", Length: 5, User: &User{ID: 10}}, true},
		{"ROLEX", Entity{Type: "text_mention", Length: 5, User: &User{ID: 11}}, false},
		{"ROLEX", Entity{Type: "text_link", Length: 5, URL: "tg://user?id=10"}, true},
		{"ROLEX", Entity{Type: "text_link", Length: 5, URL: "https://t.me/demo_bot"}, true},
		{"ROLEX", Entity{Type: "text_link", Length: 5, URL: "https://t.me/other_bot"}, false},
	} {
		m := Message{Text: c.text, Entities: []Entity{c.entity}}
		if m.AddressedTo("demo_bot", 10) != c.yes {
			t.Errorf("bad tag %q %v", c.text, c.entity.Type)
		}
	}
}
