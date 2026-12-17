package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"rolex/internal/backend/claude"
	"rolex/internal/continuity"
	"rolex/internal/gateway"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"time"
	"unicode/utf8"
)

// No network transport or external CLI. The fixture returns rune counts only.
func contextCheck(home, persona string) error {
	prompt, e := continuity.Persona(home, persona)
	if e != nil {
		return e
	}
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	dir, e := os.MkdirTemp("", "rolex-count-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	db, e := store.Open(dir)
	if e != nil {
		return e
	}
	defer db.Close()
	user := telegram.Rule{Private: true, Profile: "dm", Access: "local", Workspace: "private", Users: map[int64]bool{42: true}, Admins: map[int64]bool{42: true}}
	room := telegram.Rule{Profile: "room", Access: "local", Workspace: "room", Users: user.Users, Admins: user.Admins, Free: true}
	p := telegram.Policy{Bot: "fixture_bot", BotID: 10, Chats: map[int64]telegram.Rule{42: user, -20: room}}
	msg := func(i int64, text string, group bool) telegram.Update {
		m := &telegram.Message{ID: i + 100, From: telegram.User{ID: 42}, Text: text, Chat: telegram.Chat{ID: 42, Type: "private"}}
		if group {
			m.Chat = telegram.Chat{ID: -20, Type: "supergroup", Forum: true}
			m.Topic = true
			m.Thread = 7
		}
		return telegram.Update{ID: i, Message: m}
	}
	dm, e := p.Admit(msg(1, "ssh", false))
	if e != nil {
		return e
	}
	shared, e := p.Admit(msg(2, "ssh", true))
	if e != nil {
		return e
	}
	const name = "devops/hermes-telegram-notification-ops"
	const arg = name + "::Offline route handover\ncheck"
	profile := continuity.Profile{Owner: dm.Scope, Persona: prompt, Home: home, Groups: map[telegram.Scope]string{shared.Scope: "public"}, Skills: map[string]bool{name: true}}
	selected, _, e := profile.Skill(dm.Scope, arg)
	if e != nil {
		return e
	}
	// Measure owner persona separately; do not put personal data into argv.
	chars := utf8.RuneCountInString
	count := chars(prompt)
	profile.Persona = "local-only"
	g := gateway.NewProfiled(db, func() telegram.Policy { return p }, func(s telegram.Scope) (claude.Config, bool) {
		return claude.Config{Home: dir, Dir: dir, Binary: exe, Model: "rolex-counter-fixture"}, true
	}, profile)
	defer g.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var sizes []int
	for i, x := range []string{"ssh", "ssh", "ssh", "/skill " + arg, "/skill " + arg} {
		id := int64(i + 1)
		if _, e = g.Ingest(msg(id, x, i == 2)); e != nil {
			return e
		}
		if e = g.Work(ctx); e != nil {
			return e
		}
		e = g.Deliver(ctx, func(_ context.Context, d store.Delivery) (int64, error) {
			var n int
			if err := json.Unmarshal([]byte(d.Body), &n); err != nil || n <= 0 {
				return 0, errors.New("invalid counter")
			}
			sizes = append(sizes, n)
			return id + 500, nil
		})
		if e != nil {
			return e
		}
	}
	if len(sizes) != 5 || sizes[0] <= 3 || sizes[1] != 3 || sizes[2] != 3 || sizes[3] < chars(selected.Body) || sizes[4] >= sizes[3] || sizes[4] != chars("[reuse "+selected.Name+"]\ncheck") || !strings.HasSuffix(selected.Name, "handover") {
		return errors.New("unexpected wire size")
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"mode": "offline-count-only", "persona_chars": count, "memory_user_messages": sizes[:2], "group_user_message": sizes[2], "skill_section_chars": chars(selected.Body), "skill_user_messages": sizes[3:]})
}
