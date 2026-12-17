package main

import (
	"rolex/internal/telegram"
	"testing"
)

func TestRelayOwnerScope(t *testing.T) {
	c := relayConfig{Owner: 42, Group: -10, BotID: 20, Since: 1, Topics: []int64{7}}
	p, o, m, e := c.scopes()
	if e != nil || !p.Allows(o, true) || len(m) != 1 {
		t.Fatal(e)
	}
	for s := range m {
		if !p.Allows(s, true) {
			t.Fatal()
		}
		s.Thread = 199
		if m[s] != "" {
			t.Fatal()
		}
		s.Thread = 7
		s.Sender = 43
		if p.Allows(s, false) {
			t.Fatal()
		}
		s.Sender = 42
		s.Chat = -20
		if p.Allows(s, false) {
			t.Fatal()
		}
	}
	c.Topics = []int64{7, 7}
	if _, _, _, e = c.scopes(); e != telegram.Denied {
		t.Fatal()
	}
}
