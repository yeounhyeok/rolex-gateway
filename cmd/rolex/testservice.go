package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"rolex/internal/backend/claude"
	"rolex/internal/continuity"
	"rolex/internal/gateway"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"rolex/internal/tgwire"
	"rolex/internal/worker"
	"strings"
	"syscall"
	"time"
)

// This entry point cannot take over the production bot. Both processes read
// the same short-lived operator grant. Only the front reads the test token.
type testGrant struct {
	Since     int64  `json:"starts_unix"`
	Bot       string `json:"bot"`
	ID        int64  `json:"bot_id"`
	Owner     int64  `json:"owner"`
	Group     int64  `json:"group"`
	Topic     int64  `json:"topic"`
	Exclusive bool   `json:"exclusive_test_bot"`
	Until     int64  `json:"expires_unix"`
	Mode      string `json:"mode"`
	Native    bool   `json:"authorize_native"`
	Planner   bool   `json:"owner_read_and_todo"`
}

var testName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{1,28}[bB][oO][tT]$`)

func (a testGrant) valid() bool {
	now := time.Now().Unix()
	return a.Since > 0 && a.Since <= now && a.Until-a.Since <= 3600 && a.Exclusive && a.ID > 0 && a.Owner > 0 && a.Owner != a.ID && testName.MatchString(a.Bot) && !strings.EqualFold(a.Bot, "hermes_rolex_bot") && a.Until > now && a.Until <= now+3600 && ((a.Mode == "diagnostic" && !a.Native && !a.Planner) || (a.Mode == "haiku" && a.Native)) && ((a.Group == 0 && a.Topic == 0) || (a.Group < 0 && a.Topic > 1))
}
func privateTestFile(path string) ([]byte, error) {
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, telegram.Denied
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || st.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, telegram.Denied
	}
	b, e := io.ReadAll(io.LimitReader(f, 4097))
	if e != nil || len(b) > 4096 {
		return nil, telegram.Denied
	}
	return b, nil
}
func grantAt(root string) (a testGrant, err error) {
	b, e := privateTestFile(filepath.Join(root, "telegram-test.json"))
	if e != nil {
		return a, e
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&a) != nil || d.Decode(new(any)) != io.EOF || !a.valid() {
		return testGrant{}, telegram.Denied
	}
	return a, nil
}
func (a testGrant) policy() (telegram.Policy, telegram.Scope) {
	users := map[int64]bool{a.Owner: true}
	dm := telegram.Rule{Since: a.Since, Users: users, Admins: users, Private: true, Profile: "test-owner", Workspace: "dedicated", Access: a.Mode}
	p := telegram.Policy{Bot: a.Bot, BotID: a.ID, Chats: map[int64]telegram.Rule{a.Owner: dm}}
	if a.Group < 0 {
		p.Chats[a.Group] = telegram.Rule{Since: a.Since, Users: users, Admins: users, Free: true, Profile: "test-topic", Workspace: "dedicated", Access: a.Mode, OnlyThread: a.Topic}
	}
	return p, telegram.Scope{Bot: a.Bot, Kind: "dm", Chat: a.Owner, Sender: a.Owner, Profile: dm.Profile, Workspace: dm.Workspace, Access: dm.Access}
}
func (a testGrant) dir(root string) string {
	// A new lease never executes a queue that belonged to an expired grant.
	b, _ := json.Marshal(a)
	return filepath.Join(root, fmt.Sprintf("tgtest-%x", sha256.Sum256(b))[:31])
}
func safeTestDir(dir string) bool {
	real, e := filepath.EvalSymlinks(dir)
	st, err := os.Lstat(dir)
	return e == nil && real == dir && err == nil && st.IsDir() && st.Mode().Perm() == 0700 && st.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}
func testLock(root, name string) (*os.File, error) {
	f, e := os.OpenFile(filepath.Join(root, name), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if e != nil {
		return nil, e
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, telegram.Denied
	}
	return f, nil
}
func runTestService(role string) error {
	home, e := os.UserHomeDir()
	if e != nil {
		return e
	}
	root := filepath.Join(home, ".rolex")
	if !safeTestDir(root) {
		return telegram.Denied
	}
	a, e := grantAt(root)
	if e != nil {
		return e
	}
	dir := a.dir(root)
	sig, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithDeadline(sig, time.Unix(a.Until, 0))
	defer cancel()
	policy, owner := a.policy()
	current := func() telegram.Policy {
		if b, e := grantAt(root); ctx.Err() == nil && e == nil && a == b {
			return policy
		}
		return telegram.Policy{}
	}
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if current().BotID == 0 {
					cancel()
					return
				}
			}
		}
	}()
	if role == "test-front" {
		if !safeTestDir(dir) {
			return telegram.Denied
		}
		lock, e := testLock(root, "test-front.lock")
		if e != nil {
			return e
		}
		defer lock.Close()
		b := []byte(os.Getenv("ROLEX_TEST_BOT_TOKEN"))
		if len(b) == 0 {
			b, e = privateTestFile(filepath.Join(root, "telegram-test.token"))
			if e != nil {
				return e
			}
		}
		wire, e := tgwire.New(strings.TrimSpace(string(b)))
		if e != nil {
			return e
		}
		if wire.VerifyDedicated(ctx, a.ID, a.Bot) != nil {
			return telegram.Denied
		}
		return pump(ctx, wire, worker.Client{Path: filepath.Join(dir, "worker.sock")}, current)
	}
	if role != "test-worker" {
		return telegram.Denied
	}
	lock, e := testLock(root, "test-worker.lock")
	if e != nil {
		return e
	}
	defer lock.Close()
	if e = os.Mkdir(dir, 0700); e != nil && !os.IsExist(e) {
		return e
	}
	if !safeTestDir(dir) {
		return telegram.Denied
	}
	db, e := store.Open(dir)
	if e != nil {
		return e
	}
	defer db.Close()
	var g *gateway.Engine
	if a.Mode == "diagnostic" {
		g = diagnosticEngine(db, current)
	} else {
		guard, err := testLock(root, "gateway.lock")
		if err != nil {
			return err
		}
		defer guard.Close()
		if a.Planner && !safeTestDir(filepath.Join(root, "test-input")) {
			return telegram.Denied
		}
		pair, _, err := claude.PairStatus(ctx, root, filepath.Join(home, ".local/bin/claude"))
		if err != nil {
			return err
		}
		h := filepath.Join(home, ".rolex", "history")
		persona, err := continuity.Persona(h, "plans/rolex-handoff-20261216/owner-prompt.md")
		if err != nil {
			return err
		}
		profile := continuity.Profile{Owner: owner, Home: h, Persona: persona, Groups: map[telegram.Scope]string{}}
		if a.Group < 0 {
			s := telegram.Scope{Bot: a.Bot, Kind: "topic", Chat: a.Group, Thread: a.Topic, Sender: a.Owner, Workspace: "dedicated", Profile: "test-topic", Access: a.Mode}
			profile.Groups[s] = "공유 테스트 토픽입니다. 개인 자료를 사용하지 마시고 존댓말로 간결하게 답변해 주세요."
		}
		g, e = gateway.NewDualScoped(db, current, profile, pair, a.Mode, nil, a.Planner)
		if e != nil {
			return e
		}
	}
	defer g.Close()
	scratch := filepath.Join(dir, "scratch")
	if e = os.Mkdir(scratch, 0700); e != nil && !os.IsExist(e) {
		return e
	}
	if e = g.AttachLocal(owner, scratch); e != nil {
		return e
	}
	return worker.Serve(ctx, dir, g, nil)
}

// An actual cancellable local job, not model output. No cloud calls, message
// echo, fabricated usage, or access to a user's profile in diagnostic mode.
type diagnosticStream struct {
	job     int64
	resumed bool
}

func (d *diagnosticStream) Close() {}
func (d *diagnosticStream) Send(ctx context.Context, _ string, _ func(string)) (claude.Result, error) {
	body := "진단 모드입니다. 대화 수신이 정상입니다."
	if d.job > 0 {
		if d.resumed {
			body = fmt.Sprintf("진단 작업 #%d을 이어서 처리했습니다.", d.job)
		} else {
			timer := time.NewTimer(12 * time.Second)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return claude.Result{}, ctx.Err()
			case <-timer.C:
			}
			body = fmt.Sprintf("진단 작업 #%d을 완료했습니다. 이 메시지에 답장해 주세요.", d.job)
		}
	}
	d.resumed = true
	return claude.Result{Text: body}, ctx.Err()
}
func diagnosticEngine(db *store.Store, p func() telegram.Policy) *gateway.Engine {
	return gateway.New(db, p, func(t store.Turn) (session.Stream, error) { return &diagnosticStream{t.Job, t.Resume}, nil })
}

type transport interface {
	PollOnce(context.Context, func(telegram.Update) (store.Action, error)) (int, error)
	Send(context.Context, store.Delivery) (int64, error)
}

// Sending cannot wait for an inbound long poll to return. Any uncertain
// transport or IPC error stops this front, never the independent worker.
func pump(parent context.Context, wire transport, w worker.Client, policy func() telegram.Policy) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	done := make(chan error, 2)
	go func() {
		for ctx.Err() == nil {
			if policy().BotID <= 0 {
				done <- telegram.Denied
				return
			}
			_, err := wire.PollOnce(ctx, func(u telegram.Update) (store.Action, error) {
				if policy().BotID <= 0 {
					return store.Action{}, telegram.Denied
				}
				return w.ConsumeContext(ctx, u)
			})
			if err != nil {
				done <- err
				return
			}
		}
		done <- ctx.Err()
	}()
	go func() {
		tick := time.NewTicker(150 * time.Millisecond)
		defer tick.Stop()
		for ctx.Err() == nil {
			err := w.Deliver(ctx, func(sctx context.Context, d store.Delivery) (int64, error) {
				if !policy().Allows(d.Scope, d.Job > 0 || d.Command != "") {
					return 0, telegram.Denied
				}
				return wire.Send(sctx, d)
			})
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				done <- err
				return
			}
			if err == nil {
				continue
			}
			select {
			case <-tick.C:
			case <-ctx.Done():
			}
		}
		done <- ctx.Err()
	}()
	e := <-done
	cancel()
	<-done
	if parent.Err() != nil {
		return nil
	}
	return e
}
