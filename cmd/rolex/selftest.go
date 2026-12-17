package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"rolex/internal/backend/claude"
	"rolex/internal/gateway"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"time"
)

// This child is an explicit stream-json fixture. It cannot start a real CLI.
func fixture(args []string) error {
	if len(args) < 4 || args[0] != "-p" || (args[len(args)-3] != "rolex-offline-fixture" && args[len(args)-3] != "rolex-counter-fixture") {
		return errors.New("invalid fixture invocation")
	}
	mode, id := args[len(args)-2], args[len(args)-1]
	if mode != "--resume" && mode != "--session-id" {
		return errors.New("invalid session mode")
	}
	in := json.NewDecoder(os.Stdin)
	out := json.NewEncoder(os.Stdout)
	for i := 1; ; i++ {
		var msg struct {
			Type    string
			ID      string `json:"session_id"`
			Message struct{ Role, Content string }
		}
		if e := in.Decode(&msg); e != nil {
			return e
		}
		if msg.Type != "user" || msg.Message.Role != "user" || msg.ID != id {
			return errors.New("bad frame")
		}
		text := fmt.Sprintf("%d", len([]rune(msg.Message.Content)))
		if args[len(args)-3] == "rolex-offline-fixture" {
			if msg.Message.Content == "TEST-HOLD" && os.Getenv("HOME") != "" {
				// Test-only child in a private disposable directory. An exclusive marker
				// also fails the rehearsal on a second execution of the same job.
				if cwd, err := os.Getwd(); err != nil || cwd != os.Getenv("HOME") || !strings.HasPrefix(filepath.Base(cwd), "rg-") {
					return noProof
				}
				f, err := os.OpenFile("fixture-running", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
				if err != nil {
					return err
				}
				f.Close()
				timer := time.NewTimer(12 * time.Second)
				tick := time.NewTicker(10 * time.Millisecond)
				for {
					if _, err = os.Stat("fixture-release"); err == nil {
						break
					}
					select {
					case <-timer.C:
						tick.Stop()
						return noProof
					case <-tick.C:
					}
				}
				timer.Stop()
				tick.Stop()
			}
			text = fmt.Sprintf("%s:%s:%d:%s", id, mode, i, msg.Message.Content)
		}
		if e := out.Encode(map[string]any{"type": "result", "subtype": "success", "is_error": false, "session_id": id, "result": text, "usage": map[string]int{"input_tokens": 1}}); e != nil {
			return e
		}
	}
}
func selftest() error {
	dir, e := os.MkdirTemp("", "rolex-check-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	cfg := claude.Config{Binary: exe, Dir: dir, Home: dir, Prompt: "offline", Model: "rolex-offline-fixture"}
	rule := telegram.Rule{Profile: "isolated", Access: "test", Workspace: "fixture", Free: true, Users: map[int64]bool{42: true}, Admins: map[int64]bool{42: true}}
	policy := func() telegram.Policy {
		return telegram.Policy{Bot: "fixture_bot", BotID: 10, Chats: map[int64]telegram.Rule{-20: rule}}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var original string
	var deliveries int
	phase := func(reopen bool) error {
		db, e := store.Open(dir)
		if e != nil {
			return e
		}
		defer db.Close()
		g := gateway.New(db, policy, gateway.Claude(func(s telegram.Scope) (claude.Config, bool) { return cfg, policy().Allows(s, false) }))
		defer g.Close()
		for _, i := range []int64{1, 2, 3, 4} {
			if !reopen && i == 4 || reopen && (i == 2 || i == 3) {
				continue
			}
			text := "ping"
			if i == 3 {
				text = "/job ping"
			}
			u := telegram.Update{ID: i, Message: &telegram.Message{ID: 100 + i, Text: text, From: telegram.User{ID: 42}, Chat: telegram.Chat{ID: -20, Type: "supergroup", Forum: true}, Topic: true, Thread: 7}}
			a, e := g.Ingest(u)
			if e != nil {
				return e
			}
			if a.Duplicate != (reopen && i == 1) {
				return errors.New("dedup mismatch")
			}
			if a.Duplicate {
				continue
			}
			if e = g.Work(ctx); e != nil {
				return e
			}
			e = g.Deliver(ctx, func(_ context.Context, d store.Delivery) (int64, error) {
				if d.Source != 100+i || d.Scope.Chat != -20 || d.Scope.Destination()["message_thread_id"] != int64(7) {
					return 0, errors.New("origin mismatch")
				}
				var id string
				var mode string
				var count int
				body := d.Body
				if i == 3 {
					prefix := fmt.Sprintf("#%d done · ", a.Job)
					if len(body) < len(prefix) || body[:len(prefix)] != prefix || a.Job == 0 {
						return 0, errors.New("job mismatch")
					}
					body = body[len(prefix):]
				}
				if len(body) < 36 {
					return 0, errors.New("short result")
				}
				id = body[:36]
				if i == 1 {
					original = id
				}
				mode = "--session-id"
				count = 1
				if i == 2 {
					count = 2
				}
				if i == 4 {
					mode = "--resume"
				}
				if (id == original) != (i != 3) || body != fmt.Sprintf("%s:%s:%d:ping", id, mode, count) {
					return 0, errors.New("unexpected native session, process reuse or resume mode")
				}
				deliveries++
				return 200 + i, nil
			})
			if e != nil {
				return e
			}
		}
		if g.Work(ctx) != sql.ErrNoRows || g.Deliver(ctx, func(context.Context, store.Delivery) (int64, error) { return 0, errors.New("unexpected delivery") }) != sql.ErrNoRows {
			return errors.New("queue not empty")
		}
		return nil
	}
	if e = phase(false); e != nil {
		return e
	}
	if e = phase(true); e != nil {
		return e
	}
	if deliveries != 4 {
		return errors.New("delivery count mismatch")
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"mode": "offline-stream-fixture", "deliveries": deliveries, "warm_reuse": true, "job_isolated": true, "resume_flag": true, "restart_dedup": true})
}
