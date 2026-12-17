package worker

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"rolex/internal/backend/claude"
	"rolex/internal/gateway"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"testing"
	"time"
)

func sample(n int64, text string) telegram.Update {
	return telegram.Update{ID: n, Message: &telegram.Message{ID: 100 + n, From: telegram.User{ID: 42}, Chat: telegram.Chat{ID: -20, Type: "supergroup", Forum: true}, Topic: true, Thread: 7, Text: text}}
}
func rule() telegram.Policy {
	return telegram.Policy{Bot: "test_bot", BotID: 11, Chats: map[int64]telegram.Rule{-20: {Profile: "group", Workspace: "test", Access: "chat", Users: map[int64]bool{42: true, 43: true}, Admins: map[int64]bool{42: true}, Free: true}}}
}

// This helper represents just the ingress process. It has no SQLite handle.
func TestFrontProcess(t *testing.T) {
	if os.Getenv("ROLEX_TEST_FRONT") == "" {
		t.Skip("child only")
	}
	c := Client{os.Getenv("ROLEX_TEST_FRONT")}
	a, e := c.Ingest(sample(1, "/job work"))
	if e != nil || a.Job != 1 {
		t.Fatal(e)
	}
	fmt.Println("accepted")
	bufio.NewReader(os.Stdin).ReadByte()
}

type command struct {
	dir    string
	start  chan int
	finish chan struct{}
}

func (s command) Close() {}
func (s command) Send(ctx context.Context, x string, _ func(string)) (claude.Result, error) {
	if x != "work" && x != "hold" {
		return claude.Result{Text: x}, nil
	}
	// Static local command. No test input is ever interpreted as a command.
	child := exec.CommandContext(ctx, "/bin/sh", "-c", `printf 'once\n' >> starts; read signal && printf 'done\n' >> finishes`)
	child.Dir = s.dir
	child.Env = []string{"PATH=/usr/bin:/bin"}
	in, e := child.StdinPipe()
	if e != nil {
		return claude.Result{}, e
	}
	defer in.Close()
	if e = child.Start(); e != nil {
		return claude.Result{}, e
	}
	s.start <- child.Process.Pid
	select {
	case <-s.finish:
		fmt.Fprintln(in, "release")
	case <-ctx.Done():
	}
	e = child.Wait()
	return claude.Result{Text: "finished"}, e
}
func TestSeparateIngressDeathAndStop(t *testing.T) {
	dir, e := os.MkdirTemp("", "w-")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(dir)
	db, e := store.Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	s := command{dir, make(chan int, 2), make(chan struct{}, 1)}
	g := gateway.New(db, rule, func(turn store.Turn) (session.Stream, error) { return s, nil })
	defer g.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, dir, g, ready) }()
	select {
	case <-ready:
	case e := <-done:
		t.Fatal(e)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	path := filepath.Join(dir, "worker.sock")
	front := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFrontProcess$")
	front.Env = append(os.Environ(), "ROLEX_TEST_FRONT="+path)
	stdin, _ := front.StdinPipe()
	defer stdin.Close()
	stdout, _ := front.StdoutPipe()
	if e = front.Start(); e != nil {
		t.Fatal(e)
	}
	if line, _ := bufio.NewReader(stdout).ReadString('\n'); line != "accepted\n" {
		t.Fatal("front failed", line)
	}
	var pid int
	select {
	case pid = <-s.start:
	case <-ctx.Done():
		t.Fatal("no start")
	}
	if e = front.Process.Kill(); e != nil {
		t.Fatal(e)
	}
	if front.Wait() == nil {
		t.Fatal("front was not interrupted")
	}
	t.Log("terminated the test ingress; independent child still running")
	c := Client{path}
	push := func(n int64, x string) store.Action {
		t.Helper()
		a, e := c.IngestContext(ctx, sample(n, x))
		if e != nil {
			t.Fatal(e)
		}
		return a
	}
	expect := func(n int64, x string) {
		t.Helper()
		for ctx.Err() == nil {
			e := c.Deliver(ctx, func(_ context.Context, d store.Delivery) (int64, error) {
				if d.Source != 100+n || d.Scope.Thread != map[bool]int64{true: 8, false: 7}[n == 4] || !strings.Contains(d.Body, x) {
					return 0, fmt.Errorf("wrong delivery")
				}
				return 200 + n, nil
			})
			if e == nil {
				return
			}
			if !errors.Is(e, sql.ErrNoRows) {
				t.Fatalf("delivery %d: %v", n, e)
			}
			select {
			case <-ctx.Done():
			case <-time.After(time.Millisecond * 5):
			}
		}
		t.Fatal("no reply")
	}
	if !push(1, "/job work").Duplicate {
		t.Fatal("replayed update")
	}
	push(2, "아까 그거 어디까지 됐어요?")
	expect(2, "#1 · 진행 중")
	push(3, "normal")
	expect(3, "normal")
	other := sample(4, "/jobs")
	other.Message.Thread = 8
	if _, e = c.Ingest(other); e != nil {
		t.Fatal(e)
	}
	expect(4, "없습니다")
	other.Message.From.ID = 43
	other.ID = 5
	if _, e = c.Ingest(other); !errors.Is(e, telegram.Denied) {
		t.Fatal("unauthorized status")
	}
	if _, e = os.Stat(fmt.Sprintf("/proc/%d", pid)); e != nil {
		t.Fatal("lost child")
	}
	s.finish <- struct{}{}
	expect(1, "finished")
	for _, f := range []string{"starts", "finishes"} {
		b, e := os.ReadFile(filepath.Join(dir, f))
		if e != nil || strings.Count(string(b), "\n") != 1 {
			t.Fatal("wrong execution count")
		}
	}
	t.Log("one launch, one completion, same topic, concurrent chat, no foreign status")
	a := push(6, "/job hold")
	select {
	case <-s.start:
	case <-ctx.Done():
		t.Fatal("second job not started")
	}
	if !push(7, fmt.Sprintf("/stop %d", a.Job)).Stop {
		t.Fatal("cancel missed")
	}
	expect(7, "중단")
	push(8, fmt.Sprintf("/status %d", a.Job))
	expect(8, "중단됨")
	t.Log("cancelled another running job")
}
