// Package agy drives the unmodified Antigravity CLI in headless stream-json
// mode. The CLI owns login, tools and its own agent loop. ROLEX never reads its
// credentials, never calls a Google endpoint, never uses MCP or a system-prompt
// flag, and never replays a turn. A 403 suspension stops every later call.
package agy

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"rolex/internal/backend"
	"strings"
	"sync"
	"syscall"
	"time"
)

const Name = "agy"

type Config struct {
	Binary, Home, Dir, Identity, Default string
	Models                               []string
}

var modelPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{2,80}$`)
var idPattern = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
var toolPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// Marker file written after a 403. Remove it by hand once access is confirmed.
func suspended(home string) string { return filepath.Join(home, ".rolex", "agy-suspended") }
func Blocked(home string) bool {
	_, err := os.Lstat(suspended(home))
	return err == nil
}
func block(home string) {
	if f, err := os.OpenFile(suspended(home), os.O_CREATE|os.O_WRONLY|os.O_TRUNC|syscall.O_NOFOLLOW, 0600); err == nil {
		fmt.Fprintln(f, time.Now().Format(time.RFC3339))
		f.Close()
	}
}

func (cfg Config) env() []string {
	env := []string{"HOME=" + cfg.Home, "PATH=" + filepath.Dir(cfg.Binary) + ":" + filepath.Join(cfg.Home, ".local/bin") + ":/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin", "LANG=C.UTF-8", "TZ=Asia/Seoul"}
	run := fmt.Sprintf("/run/user/%d", os.Geteuid())
	if os.Getenv("XDG_RUNTIME_DIR") == run {
		env = append(env, "XDG_RUNTIME_DIR="+run)
		if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "unix:path="+run+"/bus" {
			env = append(env, "DBUS_SESSION_BUS_ADDRESS=unix:path="+run+"/bus")
		}
	}
	return append(env, fmt.Sprintf("AGY_CLI_AUTO_COMPACT_OVERRIDE=%d", backend.CompactAt))
}

// Identity names the local CLI login directory only. Credentials are never read,
// so a different Google login behind the same HOME is not detected.
func identity(home string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte("agy\x00"+home))) }

type modelCache struct {
	At, BinaryMTime, BinarySize int64
	Models                      []string
}

// A CLI update can expose new model IDs before the daily cache expires.
func Probe(ctx context.Context, cfg Config, cache string) (Config, error) {
	return probe(ctx, cfg, cache, false)
}

// Refresh always checks the CLI, even when only the server-side list changed.
func Refresh(ctx context.Context, cfg Config, cache string) (Config, error) {
	return probe(ctx, cfg, cache, true)
}

func probe(ctx context.Context, cfg Config, cache string, fresh bool) (Config, error) {
	if !filepath.IsAbs(cfg.Binary) || !filepath.IsAbs(cfg.Home) || !filepath.IsAbs(cfg.Dir) || Blocked(cfg.Home) {
		return Config{}, backend.ErrAccount
	}
	cfg.Identity = identity(cfg.Home)
	info, err := os.Stat(cfg.Binary)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return Config{}, backend.ErrAccount
	}
	stamp := info.ModTime().UnixNano()
	var models []string
	if !fresh {
		b, err := os.ReadFile(cache)
		var c modelCache
		if err == nil && json.Unmarshal(b, &c) == nil && c.BinaryMTime == stamp && c.BinarySize == info.Size() {
			if age := time.Since(time.Unix(c.At, 0)); age >= 0 && age < 24*time.Hour {
				models = c.Models
				for _, m := range models {
					if !modelPattern.MatchString(m) {
						models = nil
						break
					}
				}
			}
		}
	}
	if len(models) == 0 {
		cmd := exec.CommandContext(ctx, cfg.Binary, "models")
		cmd.Dir, cmd.Env = cfg.Dir, cfg.env()
		cmd.WaitDelay = time.Second
		out, err := cmd.Output()
		if err != nil {
			if exit, ok := err.(*exec.ExitError); ok {
				s := Stream{Config: cfg}
				_ = s.classify(string(out) + "\n" + string(exit.Stderr))
			}
			return Config{}, backend.ErrAccount
		}
		if Blocked(cfg.Home) {
			return Config{}, backend.ErrAccount
		}
		models = parseModels(string(out))
		if len(models) == 0 {
			return Config{}, backend.ErrAccount
		}
		if f, err := os.CreateTemp(filepath.Dir(cache), ".agy-models-*"); err == nil {
			defer os.Remove(f.Name())
			err = json.NewEncoder(f).Encode(modelCache{At: time.Now().Unix(), Models: models, BinaryMTime: stamp, BinarySize: info.Size()})
			if closeErr := f.Close(); err == nil && closeErr == nil {
				_ = os.Rename(f.Name(), cache)
			}
		}
	}
	cfg.Models, cfg.Default = models, models[0]
	for _, m := range models {
		if strings.HasPrefix(m, "gemini-") && strings.HasSuffix(m, "-medium") {
			cfg.Default = m
			break
		}
	}
	return cfg, nil
}

// Each line is "<id>\t<label>". Anything else is progress text.
func parseModels(out string) []string {
	var models []string
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		id, _, ok := strings.Cut(line, "\t")
		if ok && modelPattern.MatchString(id) && !seen[id] {
			seen[id] = true
			models = append(models, id)
		}
	}
	return models
}

// Stream is one CLI process holding one conversation. The conversation ID is
// created by the CLI, persisted through Bind and never taken from chat.
type Stream struct {
	Config                      Config
	Model, Prompt, Conversation string
	// PromptHash is what the conversation already carries. The system guide
	// is prefixed to a prompt only when it is new or has changed.
	PromptHash string
	Bind       func(conversation, promptHash string) error

	cmd      *exec.Cmd
	in       io.WriteCloser
	out      io.ReadCloser
	scan     *bufio.Scanner
	id       string
	once     sync.Once
	baseline *tokens
}

func hashOf(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func (s *Stream) start() error {
	c := s.Config
	if !filepath.IsAbs(c.Binary) || !filepath.IsAbs(c.Dir) || !modelPattern.MatchString(s.Model) || Blocked(c.Home) {
		return backend.ErrAccount
	}
	if s.Conversation != "" && !idPattern.MatchString(s.Conversation) {
		return backend.ErrAccount
	}
	var args []string
	if s.Conversation != "" {
		args = append(args, "--conversation", s.Conversation)
	}
	// Same trust level as the Codex and Claude owner sessions. No MCP, no slash
	// commands, no system-prompt flag.
	args = append(args, "--model", s.Model, "--input-format", "stream-json", "--output-format", "stream-json", "--dangerously-skip-permissions", "--disable-slash-commands")
	cmd := exec.Command(c.Binary, args...)
	cmd.Dir, cmd.Env = c.Dir, c.env()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, e := cmd.StdinPipe()
	if e != nil {
		return e
	}
	out, e := cmd.StdoutPipe()
	if e != nil {
		in.Close()
		return e
	}
	if e = cmd.Start(); e != nil {
		in.Close()
		out.Close()
		return e
	}
	s.cmd, s.in, s.out = cmd, in, out
	s.scan = bufio.NewScanner(out)
	s.scan.Buffer(make([]byte, 65536), 16<<20)
	return nil
}

func (s *Stream) kill() {
	if s.cmd != nil && s.cmd.Process != nil {
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
	}
}

func (s *Stream) Close() {
	s.once.Do(func() {
		if s.cmd == nil {
			return
		}
		_ = s.in.Close()
		timer := time.AfterFunc(1500*time.Millisecond, s.kill)
		defer timer.Stop()
		for s.scan.Scan() {
		}
		_ = s.cmd.Wait()
	})
}

type event struct {
	Event string
	// The real init event carries the ID at the top level, not inside init.
	ConversationID string `json:"conversation_id"`
	Init           struct {
		PermissionMode string `json:"permission_mode"`
	}
	Step struct {
		ConversationID string `json:"conversation_id"`
		Index          int    `json:"step_index"`
		StepType       string `json:"step_type"`
		ToolName       string `json:"tool_name"`
		TextDelta      string `json:"text_delta"`
	} `json:"step_update"`
	Result struct {
		ConversationID string `json:"conversation_id"`
		Status         string
		Response       string
		Error          string
		FinishedReason string `json:"finished_reason"`
		Usage          counters
	}
}

func (s *Stream) fail(code string) error { return &backend.Failure{Code: code} }

// classify is local text matching only. It never forwards CLI or model text.
func (s *Stream) classify(msg string) error {
	m := strings.ToLower(msg)
	switch {
	case strings.Contains(m, "403 forbidden") || strings.Contains(m, "permission_denied") || strings.Contains(m, "disabled in this account") || strings.Contains(m, "terms of service"):
		block(s.Config.Home)
		return s.fail("access_denied")
	case strings.Contains(m, "not logged in") || strings.Contains(m, "unauthenticated") || strings.Contains(m, "invalid_grant"):
		return s.fail("auth")
	case strings.Contains(m, "503") || strings.Contains(m, "model_capacity_exhausted"):
		return s.fail("capacity")
	case strings.Contains(m, "model") && (strings.Contains(m, "not found") || strings.Contains(m, "invalid") || strings.Contains(m, "unknown")):
		return s.fail("invalid_model")
	}
	return s.fail("model_error")
}

// Send has one owner. Interruption kills the dedicated process; the prompt is
// never replayed.
func (s *Stream) Send(ctx context.Context, text string, delta func(string)) (backend.Result, error) {
	var zero backend.Result
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if Blocked(s.Config.Home) {
		return zero, backend.ErrAccount
	}
	content, hash := text, hashOf(s.Prompt)
	guide := s.Prompt != "" && hash != s.PromptHash
	if guide {
		label := "[시스템 안내]"
		if s.PromptHash != "" {
			label = "[시스템 안내 갱신]"
		}
		content = label + "\n" + s.Prompt + "\n\n" + text
	}
	if path := backend.Recording(ctx); path != "" {
		if s.cmd != nil {
			s.Close()
			s.cmd, s.once = nil, sync.Once{}
		}
		return s.mediaTurn(ctx, path, content, hash, guide, delta)
	}
	if s.cmd == nil {
		if err := s.start(); err != nil {
			return zero, err
		}
	}
	stop := context.AfterFunc(ctx, func() { s.kill(); _ = s.out.Close() })
	defer stop()
	msg := map[string]any{"event": "user", "message": map[string]any{"content": content}}
	if e := json.NewEncoder(s.in).Encode(msg); e != nil {
		return zero, e
	}
	seen := map[int]bool{}
	for s.scan.Scan() {
		raw := s.scan.Bytes()
		if len(raw) == 0 || raw[0] != '{' {
			continue
		}
		var v event
		if json.Unmarshal(raw, &v) != nil || v.Event == "" {
			return zero, s.fail("invalid_json")
		}
		switch v.Event {
		case "init":
			id := v.ConversationID
			if !idPattern.MatchString(id) || v.Init.PermissionMode != "always-proceed" || s.Conversation != "" && id != s.Conversation {
				return zero, s.fail("init_policy")
			}
			if s.id == "" {
				s.id = id
				if s.Conversation == "" && s.Bind != nil {
					if err := s.Bind(id, ""); err != nil {
						return zero, err
					}
				}
			}
		case "step_update":
			if s.id == "" || v.Step.ConversationID != s.id {
				continue
			}
			if v.Step.StepType == "agent_response" && v.Step.TextDelta != "" && delta != nil {
				delta(v.Step.TextDelta)
			}
			if v.Step.StepType == "tool" && !seen[v.Step.Index] {
				seen[v.Step.Index] = true
				if delta == nil {
					continue
				}
				name := "도구 실행"
				if toolPattern.MatchString(v.Step.ToolName) {
					name = v.Step.ToolName
				}
				delta(backend.ToolMark + "🔧 " + name)
			}
		case "result":
			r := v.Result
			if r.Status != "SUCCESS" || r.FinishedReason != "" {
				if ctx.Err() != nil {
					return zero, ctx.Err()
				}
				failure := s.classify(r.Error)
				if f, ok := failure.(*backend.Failure); ok && f.Code == "capacity" && len(seen) == 0 && s.id != "" && s.id == r.ConversationID && s.refused(content) {
					return zero, ErrCapacityRefused
				}
				return zero, failure
			}
			if s.id == "" || r.ConversationID != s.id || strings.TrimSpace(r.Response) == "" {
				return zero, s.fail("invalid_result")
			}
			if guide && s.Bind != nil {
				if err := s.Bind(s.id, hash); err != nil {
					return zero, err
				}
			}
			backend.TextComplete(ctx, r.Response)
			u, last := s.measure(ctx, content, r.Response, r.Usage)
			s.Conversation, s.PromptHash = s.id, hash
			return backend.Result{Text: r.Response, Usage: u, LastUsage: last, Model: s.Model, ContextWindow: contextWindow(s.Model)}, ctx.Err()
		}
	}
	if ctx.Err() != nil {
		return zero, ctx.Err()
	}
	if s.scan.Err() != nil {
		return zero, s.fail("stream_read")
	}
	return zero, s.fail("stream_closed")
}
