package main

import (
	"context"
	"path/filepath"
	"rolex/internal/gateway"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"rolex/internal/tgwire"
	"testing"
)

func TestRestartIngress(t *testing.T) {
	c := relayConfig{Owner: 42, Group: -10, Research: -11, ResearchMembers: map[int64]bool{44: false, 45: true}, BotID: 100, Since: 1, Topics: []int64{1}}
	p, _, _, err := c.scopes()
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	g := gateway.New(db, func() telegram.Policy { return p }, nil)
	defer g.Close()
	g.RestartCheck = func(context.Context) error { return nil }
	i := intake{c, db, g, func() {}}
	for idx, tc := range []struct {
		sender, chat int64
		text         string
	}{
		{42, 42, "/restart"}, {42, -10, "@" + relayName + " /restart"},
		{44, -11, "/restart"}, {45, -11, "/restart@" + relayName},
	} {
		id := int64(idx) + 1
		m := &telegram.Message{ID: id + 50, Date: 10, From: telegram.User{ID: tc.sender, Bot: tc.sender == 45}, Text: tc.text, Chat: telegram.Chat{Type: "private", ID: tc.chat}}
		if tc.chat < 0 {
			m.Chat.Type = "supergroup"
			m.Topic = true
			m.Thread = 7
		}
		if err := i.accept(tgwire.Incoming{ID: &id, Message: m}, nil); err != nil {
			t.Fatal(err)
		}
		d, err := db.TakeDelivery()
		if err != nil || d.Command != "/restart" || d.Scope.Chat != tc.chat || d.Scope.Thread != m.Thread || d.Scope.Sender != tc.sender {
			t.Fatal(idx, d, err)
		}
		if err := db.CompleteDelivery(d, id+100, false); err != nil {
			t.Fatal(err)
		}
	}
}
