package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"rolex/internal/backend/claude"
	"rolex/internal/gateway"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"rolex/internal/worker"
	"strings"
	"time"
)

var noProof = errors.New("offline rehearsal unconfirmed")

// A short-lived, synthetic Telegram frontend. It cannot connect to real bots.
func testFront() error {
	if os.Getenv("ROLEX_REHEARSE") != "offline" {
		return noProof
	}
	c := worker.Client{Path: filepath.Join(os.Getenv("ROLEX_CHECK_DIR"), "worker.sock")}
	a, e := c.ConsumeContext(context.Background(), testUpdate(1, "/job TEST-HOLD"))
	if e != nil || a.Job != 1 {
		return noProof
	}
	fmt.Println("committed")
	var x string
	fmt.Scanln(&x)
	return nil
}
func testUpdate(n int64, text string) telegram.Update {
	return telegram.Update{ID: n, Message: &telegram.Message{ID: 100 + n, From: telegram.User{ID: 42}, Chat: telegram.Chat{ID: -20, Type: "supergroup", Forum: true}, Topic: true, Thread: 7, Text: text}}
}
func rehearse() error {
	dir, e := os.MkdirTemp("", "rg-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	db, e := store.Open(dir)
	if e != nil {
		return e
	}
	defer db.Close()
	cfg := claude.Config{Binary: exe, Dir: dir, Home: dir, Model: "rolex-offline-fixture", Prompt: "offline"}
	policy := func() telegram.Policy {
		return telegram.Policy{Bot: "fixture_bot", BotID: 10, Chats: map[int64]telegram.Rule{-20: {Free: true, Users: map[int64]bool{42: true}, Admins: map[int64]bool{42: true}, Profile: "test", Workspace: "test", Access: "chat"}}}
	}
	g := gateway.New(db, policy, gateway.Claude(func(s telegram.Scope) (claude.Config, bool) { return cfg, policy().Allows(s, false) }))
	defer g.Close()
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- worker.Serve(ctx, dir, g, ready) }()
	select {
	case <-ready:
	case <-done:
		return noProof
	case <-ctx.Done():
		return noProof
	}
	defer func() { cancel(); <-done }()
	front := exec.CommandContext(ctx, exe, "_offline_front")
	front.Dir = dir
	front.Env = []string{"ROLEX_REHEARSE=offline", "ROLEX_CHECK_DIR=" + dir}
	in, e := front.StdinPipe()
	if e != nil {
		return e
	}
	defer in.Close()
	out, e := front.StdoutPipe()
	if e != nil {
		return e
	}
	if e = front.Start(); e != nil {
		return e
	}
	defer func() {
		if front.ProcessState == nil {
			front.Process.Kill()
			front.Wait()
		}
	}()
	var committed string
	if _, e = fmt.Fscanln(out, &committed); e != nil || committed != "committed" {
		return noProof
	}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	wait := func() error {
		select {
		case <-tick.C:
			return nil
		case <-ctx.Done():
			return noProof
		}
	}
	for {
		if _, e = os.Stat(filepath.Join(dir, "fixture-running")); e == nil {
			break
		}
		if wait() != nil {
			return noProof
		}
	}
	if front.Process.Kill() != nil || front.Wait() == nil {
		return noProof
	}
	c := worker.Client{Path: filepath.Join(dir, "worker.sock")}
	a, e := c.ConsumeContext(ctx, testUpdate(1, "/job TEST-HOLD"))
	if e != nil || !a.Duplicate {
		return noProof
	}
	expect := func(n int64, want string) error {
		for {
			e := c.Deliver(ctx, func(_ context.Context, d store.Delivery) (int64, error) {
				if d.Source != 100+n || d.Scope.Thread != 7 || !strings.Contains(d.Body, want) {
					return 0, noProof
				}
				return 200 + n, nil
			})
			if !errors.Is(e, sql.ErrNoRows) {
				return e
			}
			if wait() != nil {
				return noProof
			}
		}
	}
	if _, e = c.ConsumeContext(ctx, testUpdate(2, "아까 그거 어디까지 됐어요?")); e != nil || expect(2, "#1 · 진행 중") != nil {
		return noProof
	}
	if _, e = c.ConsumeContext(ctx, testUpdate(3, "foreground")); e != nil || expect(3, "foreground") != nil {
		return noProof
	}
	if os.WriteFile(filepath.Join(dir, "fixture-release"), nil, 0600) != nil || expect(1, "TEST-HOLD") != nil {
		return noProof
	}
	u := testUpdate(4, "followup")
	u.Message.Reply = &telegram.Message{ID: 201, From: telegram.User{ID: 10, Bot: true}, Chat: u.Message.Chat, Topic: true, Thread: 7}
	a, e = c.ConsumeContext(ctx, u)
	if e != nil || a.Job != 1 || expect(4, ":2:followup") != nil {
		return noProof
	}
	numbered := testUpdate(5, "/continue #1 numbered")
	if a, e = c.ConsumeContext(ctx, numbered); e != nil || a.Job != 1 || expect(5, ":3:numbered") != nil {
		return noProof
	}
	if a, e = c.ConsumeContext(ctx, numbered); e != nil || !a.Duplicate {
		return noProof
	}
	if _, e = db.TakeDelivery(); e != sql.ErrNoRows {
		return noProof
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"mode": "offline-worker-stream-fixture", "ingress_killed": true, "replay_dedup": true, "concurrent_chat": true, "status_during_job": true, "single_completion": true, "reply_reused_job": true, "numbered_reused_job": true, "thread": 7})
}
