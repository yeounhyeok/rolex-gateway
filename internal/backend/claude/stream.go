// Package claude keeps a single native CLI per active session. No provider tokens or HTTP proxy.
package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

var uuid = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)
var ErrAuthRefresh = errors.New("Claude OAuth refresh unavailable before tool use")
var ErrLimit = errors.New("Claude usage limit before tool use")
var ErrProtocol = errors.New("unconfirmed Claude turn")

type Result struct {
	Text  string          `json:"result"`
	Usage json.RawMessage `json:"usage"`
}
type Config struct {
	Binary, Home, Dir, Prompt, Model string
	Forum, LocalOnly                 bool
}
type Client struct {
	id                      string
	cmd                     *exec.Cmd
	input                   io.WriteCloser
	output                  io.ReadCloser
	scan                    *bufio.Scanner
	once                    sync.Once
	ownerTools, initialized bool
	agent, forum, localOnly bool
	lease                   *os.File
}

// ToolMark prefixes a progress line sent through the text callback (private-use rune, never model text).
const ToolMark = "\uE000"

var agentTools = []string{"Read", "Write", "Edit", "Glob", "Grep", "WebFetch", "WebSearch", "TodoWrite"}
var forumTools = []string{"WebSearch", "WebFetch", "TodoWrite"}

func (c Config) Open(id string, resume bool) (*Client, error) {
	return c.open(id, resume, false)
}
func (c Config) open(id string, resume, ownerTools bool) (*Client, error) {
	return c.start(id, resume, ownerTools, false)
}

// OpenAgent starts a restricted native session. Callers must have
// verified the exact owner scope; nothing here is reachable from a chat argument.
func (c Config) OpenAgent(id string, resume bool) (*Client, error) {
	return c.start(id, resume, false, true)
}
func (c Config) start(id string, resume, ownerTools, agent bool) (*Client, error) {
	if !uuid.MatchString(id) || !filepath.IsAbs(c.Binary) || !filepath.IsAbs(c.Dir) || !filepath.IsAbs(c.Home) || strings.TrimSpace(c.Prompt) == "" || utf8.RuneCountInString(c.Prompt) > 2000 || c.Model == "" {
		return nil, errors.New("invalid Claude profile")
	}
	mode := "--session-id"
	if resume {
		mode = "--resume"
	}
	limit, tools := "1", ""
	if ownerTools {
		limit, tools = "4", "Read,TodoWrite"
	}
	args := []string{"-p", "--max-turns", limit, "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--include-partial-messages", "--restricted", "--tools", tools, "--strict-mcp-config", "--disable-slash-commands", "--append-system-prompt", c.Prompt, "--model", c.Model, mode, id}
	var lease *os.File
	if agent {
		permitted := agentTools
		if c.Forum {
			permitted = forumTools
		}
		permitted = selectTools(permitted, c.LocalOnly)
		list := strings.Join(permitted, ",")
		args[2] = "60"
		for i := range args {
			if args[i] == "--tools" {
				args[i+1] = list
			}
		}
		args = append(args, "--permission-mode", "dontAsk")
		if list != "" {
			args = append(args, "--allowedTools", list)
		}
		var err error
		lease, err = os.OpenFile(filepath.Join(c.Home, "worker.lease"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
		if err != nil {
			return nil, ErrAccount
		}
		defer func() {
			if lease != nil {
				lease.Close()
			}
		}()
		if syscall.Flock(int(lease.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			return nil, ErrAccount
		}
	}
	cmd := exec.Command(c.Binary, args...)
	cmd.Dir = c.Dir
	cmd.Env = c.env()
	if ownerTools {
		cmd.Args = append(cmd.Args, "--permission-mode", "dontAsk", "--allowedTools", "TodoWrite", "--disallowedTools", "mcp__*", "--settings", `{"permissions":{"deny":["Read(~/.claude/**)","Read(~/.claude.json)","Read(**/.env*)","Read(**/.git/**)","Read(**/.claude/**)"]}}`)
		cmd.Env = append(cmd.Env, "CLAUDE_CODE_ENABLE_TASKS=0")
	}
	cmd.WaitDelay = time.Second
	in, e := cmd.StdinPipe()
	if e != nil {
		return nil, e
	}
	out, e := cmd.StdoutPipe()
	if e != nil {
		in.Close()
		return nil, e
	}
	if e = cmd.Start(); e != nil {
		in.Close()
		out.Close()
		return nil, e
	}
	s := bufio.NewScanner(out)
	s.Buffer(make([]byte, 8192), 4<<20)
	held := lease
	lease = nil
	return &Client{lease: held, forum: c.Forum, localOnly: c.LocalOnly, ownerTools: ownerTools, agent: agent, id: id, cmd: cmd, input: in, output: out, scan: s}, nil
}
func (c *Client) Close() {
	c.once.Do(func() {
		// EOF lets a successfully completed CLI flush its session on normal shutdown.
		// Cancellation still kills in Send; never wait indefinitely for an idle child.
		_ = c.input.Close()
		timer := time.AfterFunc(1500*time.Millisecond, func() { _ = c.cmd.Process.Kill(); _ = c.output.Close() })
		defer timer.Stop()
		for c.scan.Scan() {
		}
		_ = c.cmd.Wait()
		if c.lease != nil {
			c.lease.Close()
		}
	})
}

type event struct {
	Result
	Type, Subtype string
	ID            string            `json:"session_id"`
	Failed        *bool             `json:"is_error"`
	Tools         []string          `json:"tools"`
	Servers       []json.RawMessage `json:"mcp_servers"`
	Parent        string            `json:"parent_tool_use_id"`
	Event         struct{ Delta struct{ Type, Text string } }
	APIError      bool `json:"isApiErrorMessage"`
	Message       struct {
		Model   string
		Content []struct {
			Type, Name, Text string
			Input            map[string]any
		}
	}
}

// Tool arguments can contain credentials, file paths and user content.
func describe(name string, _ map[string]any) string {
	for _, n := range agentTools {
		if name == n {
			return "🔧 " + name
		}
	}
	return "🔧 도구 실행"
}

func validAgentTools(tools []string) bool { return validSet(tools, agentTools) }
func validSet(tools, allowed []string) bool {
	if len(tools) == 0 {
		return len(allowed) == 0
	}
	ok := map[string]bool{}
	for _, t := range allowed {
		ok[t] = true
	}
	seen := map[string]bool{}
	for _, t := range tools {
		if !ok[t] || seen[t] {
			return false
		}
		seen[t] = true
	}
	return true
}
func validTools(enabled bool, tools []string) bool {
	if !enabled {
		return len(tools) == 0
	}
	seen := map[string]bool{}
	for _, tool := range tools {
		if seen[tool] || (tool != "Read" && tool != "TodoWrite") {
			return false
		}
		seen[tool] = true
	}
	return seen["Read"] && seen["TodoWrite"]
}

// Send has one owner. Kill the dedicated CLI on interruption; never replay the prompt.
func (c *Client) Send(ctx context.Context, text string, delta func(string)) (Result, error) {
	var zero Result
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.cmd.Process.Kill(); _ = c.output.Close() })
	defer stop()
	msg := map[string]any{"type": "user", "session_id": c.id, "parent_tool_use_id": nil, "message": map[string]any{"role": "user", "content": userContent(ctx, text)}}
	if e := json.NewEncoder(c.input).Encode(msg); e != nil {
		return zero, e
	}
	started := false
	var refusal error
	for c.scan.Scan() {
		var v event
		if json.Unmarshal(c.scan.Bytes(), &v) != nil {
			return zero, ErrProtocol
		}
		if v.Parent != "" {
			continue
		}
		if v.ID != "" && v.ID != c.id {
			return zero, ErrProtocol
		}
		switch v.Type {
		case "system":
			if v.Subtype == "init" {
				allowed := agentTools
				if c.forum {
					allowed = forumTools
				}
				if c.agent && (!validSet(v.Tools, selectTools(allowed, c.localOnly)) || v.ID != c.id) || !c.agent && !validTools(c.ownerTools, v.Tools) || len(v.Servers) != 0 || (c.ownerTools && v.ID != c.id) {
					return zero, ErrProtocol
				}
				c.initialized = true
			}
		case "stream_event":
			if v.Event.Delta.Type == "text_delta" && delta != nil && v.ID == c.id {
				delta(v.Event.Delta.Text)
			}
		case "assistant":
			if v.ID == c.id {
				for _, b := range v.Message.Content {
					if b.Type == "tool_use" {
						started = true
					}
					if b.Type == "text" && v.Message.Model == "<synthetic>" && v.APIError {
						refusal = classifyRefusal(b.Text)
					}
					if b.Type == "text" && !v.APIError {
						started = true
					}
				}
			}
			if c.agent && delta != nil && v.ID == c.id {
				for _, b := range v.Message.Content {
					if b.Type == "tool_use" {
						delta(ToolMark + describe(b.Name, b.Input))
					}
				}
			}
		case "control_request":
			return zero, ErrProtocol
		case "result":
			if !started && v.ID == c.id && v.Failed != nil && *v.Failed {
				if refusal == nil {
					refusal = classifyRefusal(v.Text)
				}
				if refusal != nil {
					return zero, refusal
				}
			}
			if ((c.ownerTools || c.agent) && !c.initialized) || v.ID != c.id || v.Failed == nil || *v.Failed || v.Subtype != "success" || strings.TrimSpace(v.Text) == "" {
				return zero, ErrProtocol
			}
			return v.Result, ctx.Err()
		}
	}
	if ctx.Err() != nil {
		return zero, ctx.Err()
	}
	return zero, ErrProtocol
}

func classifyRefusal(s string) error {
	s = strings.ToLower(strings.TrimSpace(s))
	switch {
	case strings.HasPrefix(s, "failed to refresh oauth token"), strings.HasPrefix(s, "not logged in"), strings.HasPrefix(s, "invalid api key"):
		return ErrAuthRefresh
	case strings.HasPrefix(s, "you've hit your limit"), strings.HasPrefix(s, "you’ve hit your limit"):
		return ErrLimit
	}
	return nil
}

type localKey struct{}

func WithLocalOnly(ctx context.Context, local bool) context.Context {
	return context.WithValue(ctx, localKey{}, local)
}
func LocalOnly(ctx context.Context) bool { v, _ := ctx.Value(localKey{}).(bool); return v }
func selectTools(available []string, local bool) []string {
	if !local {
		return available
	}
	var tools []string
	for _, t := range available {
		if t != "WebSearch" && t != "WebFetch" && t != "TodoWrite" {
			tools = append(tools, t)
		}
	}
	return tools
}
