package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"rolex/internal/gateway"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"time"
)

// Exercise real local effects in a disposable workspace. No network sender,
// model, production DB, production schedule or real identities.
func localCheck() error {
	dir, e := os.MkdirTemp("", "rolex-local-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	db, e := store.Open(filepath.Join(dir, "db"))
	if e != nil {
		return e
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	p := telegram.Policy{Bot: "fixture_bot", BotID: 11, Chats: map[int64]telegram.Rule{42: {Private: true, Profile: "main", Access: "private", Workspace: "scratch", Users: map[int64]bool{42: true}, Admins: map[int64]bool{42: true}}}}
	msg := func(id int64, text string, reply int64) telegram.Update {
		m := &telegram.Message{ID: id, Chat: telegram.Chat{ID: 42, Type: "private"}, From: telegram.User{ID: 42}, Text: text}
		if reply != 0 {
			m.Reply = &telegram.Message{ID: reply, From: telegram.User{ID: 11, Bot: true}, Chat: m.Chat}
		}
		return telegram.Update{ID: id, Message: m}
	}
	owner, e := p.Admit(msg(1, "check", 0))
	if e != nil {
		return e
	}
	g := gateway.New(db, func() telegram.Policy { return p }, nil)
	defer g.Close()
	scratch := filepath.Join(dir, "files")
	if os.Mkdir(scratch, 0700) != nil || g.AttachLocal(owner.Scope, scratch) != nil {
		return noProof
	}
	var answer string
	var sent int64 = 100
	sink := func(_ context.Context, d store.Delivery) (int64, error) {
		if d.Scope != owner.Scope {
			return 0, noProof
		}
		answer = d.Body
		sent++
		return sent, nil
	}
	for i, op := range []string{"arch", "note ROLEX-local-check"} {
		id := int64(i*10 + 2)
		if _, e = g.Consume(msg(id, "/tool "+op, 0)); e != nil || g.Deliver(ctx, sink) != nil || !strings.Contains(answer, op) || !errors.Is(g.Work(ctx), sql.ErrNoRows) {
			return noProof
		}
		binding := sent
		approve := msg(id+1, "/approve", binding)
		if _, e = g.Consume(approve); e != nil || g.Work(ctx) != nil || g.Deliver(ctx, sink) != nil {
			return noProof
		}
		if i == 0 && !strings.HasPrefix(answer, "서버 아키텍처: ") {
			return noProof
		}
		if i == 1 && !strings.Contains(answer, "note-") {
			return noProof
		}
		if a, e := g.Consume(approve); e != nil || !a.Duplicate {
			return noProof
		}
		if _, e = g.Consume(msg(id+2, "/approve", binding)); e != nil || g.Deliver(ctx, sink) != nil || !errors.Is(g.Work(ctx), sql.ErrNoRows) {
			return noProof
		}
	}
	files, e := os.ReadDir(scratch)
	if e != nil || len(files) != 1 {
		return noProof
	}
	b, e := os.ReadFile(filepath.Join(scratch, files[0].Name()))
	if e != nil || string(b) != "ROLEX-local-check" {
		return noProof
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"mode": "offline-owner-approval", "uname_verified": true, "files_verified": len(files), "no_model": true, "replay_denied": true})
}
