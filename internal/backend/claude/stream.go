// Package claude keeps a single native CLI per active session. Credentials are kept out of prompts and tool events.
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
	"rolex/internal/backend"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

var uuid = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)
var ErrAuthRefresh = errors.New("Claude OAuth refresh unavailable before tool use")
var ErrLimit = errors.New("Claude usage limit before tool use")
var ErrProtocol = backend.ErrProtocol

type Result = backend.Result
type Config struct {
	Binary, Home, Dir, Prompt, Model, Effort string
	Forum, LocalOnly                         bool
	ownerHome, apiKeyFile                    string
}
type Client struct {
	id                      string
	cmd                     *exec.Cmd
	input                   io.WriteCloser
	output                  io.ReadCloser
	scan                    *bufio.Scanner
	once                    sync.Once
	ownerTools, initialized bool
	agent, yolo             bool
	permitted               []string
	lease                   *os.File
}

// ToolMark prefixes a progress line sent through the text callback (private-use rune, never model text).
const ToolMark = backend.ToolMark

var agentTools = []string{"Read", "Write", "Edit", "Glob", "Grep", "WebFetch", "WebSearch", "TodoWrite"}
var ownerToolsList = []string{"Bash", "Read", "Write", "Edit", "Glob", "Grep", "WebFetch", "WebSearch", "TodoWrite", "NotebookEdit"}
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
	if !uuid.MatchString(id) || !filepath.IsAbs(c.Binary) || !filepath.IsAbs(c.Dir) || !filepath.IsAbs(c.Home) || strings.TrimSpace(c.Prompt) == "" || utf8.RuneCountInString(c.Prompt) > 8192 || c.Model == "" {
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
	var lease *os.File
	var permitted []string
	yolo := agent && c.ownerHome != ""
	if agent {
		limit = "60"
		permitted = agentTools
		if c.Forum {
			permitted = forumTools
		}
		if yolo {
			limit = "1500"
			permitted = ownerToolsList
		}
		permitted = selectTools(permitted, c.LocalOnly)
		tools = strings.Join(permitted, ",")
		var err error
		// Independent direct sessions share a login lease. Cron and
		// restricted clients still take an exclusive lease.
		lock := syscall.LOCK_EX
		if yolo {
			lock = syscall.LOCK_SH
		}
		lease, err = c.lease(lock)
		if err != nil {
			return nil, ErrAccount
		}
		defer func() {
			if lease != nil {
				lease.Close()
			}
		}()
	}
	args := []string{"-p", "--max-turns", limit, "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--include-partial-messages", "--tools", tools, "--strict-mcp-config", "--disable-slash-commands", "--append-system-prompt", c.Prompt}
	if c.Effort != "" {
		args = append(args, "--effort", c.Effort)
	}
	if yolo {
		args = append(args, "--permission-mode", "bypassPermissions", "--setting-sources", "", "--add-dir", c.ownerHome)
	} else {
		args = append(args, "--restricted")
		if agent {
			args = append(args, "--permission-mode", "dontAsk")
			if tools != "" {
				args = append(args, "--allowedTools", tools)
			}
		}
	}
	if c.apiKeyFile != "" {
		args = append(args, "--settings", c.apiSettings())
	}
	args = append(args, "--model", c.Model, mode, id)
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
	return &Client{lease: held, yolo: yolo, permitted: permitted, ownerTools: ownerTools, agent: agent, id: id, cmd: cmd, input: in, output: out, scan: s}, nil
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
	ModelUsage            json.RawMessage `json:"modelUsage"`
	Type, Subtype, Status string
	PermissionMode        string            `json:"permissionMode"`
	ID                    string            `json:"session_id"`
	Failed                *bool             `json:"is_error"`
	Tools                 []string          `json:"tools"`
	Servers               []json.RawMessage `json:"mcp_servers"`
	Parent                string            `json:"parent_tool_use_id"`
	Event                 struct {
		Delta        struct{ Type, Text string }
		ContentBlock struct{ Type string } `json:"content_block"`
	}
	APIError       bool `json:"is_api_error_message"`
	LegacyAPIError bool `json:"isApiErrorMessage"`
	Message        struct {
		Model   string
		Usage   json.RawMessage
		Content []struct {
			Type, Name, Text string
			Input            map[string]any
		}
	}
}

// Tool arguments can contain credentials, file paths and user content.
func describe(name string, _ map[string]any) string {
	for _, n := range ownerToolsList {
		if name == n {
			return "🔧 " + name
		}
	}
	return "🔧 도구 실행"
}

func containsOwnerTools(tools []string) bool {
	for _, name := range []string{"Bash", "Read", "Write", "Edit", "Glob", "Grep"} {
		if !slices.Contains(tools, name) {
			return false
		}
	}
	return true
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
	compacted := false
	var lastUsage json.RawMessage
	started := false
	var answerModel string
	var apiMessage string
	for c.scan.Scan() {
		// User echoes and background task notifications have different message
		// schemas (in particular string content). Do not parse them as assistant turns.
		var h struct {
			Type, Subtype string
			Parent        string `json:"parent_tool_use_id"`
		}
		raw := c.scan.Bytes()
		if json.Unmarshal(raw, &h) != nil || h.Type == "" {
			return zero, &backend.Failure{Code: "invalid_json"}
		}
		if h.Parent != "" {
			if h.Type == "assistant" || h.Type == "stream_event" {
				started = true
			}
			continue
		}
		switch h.Type {
		case "system":
			if h.Subtype != "init" && h.Subtype != "compact_boundary" && h.Subtype != "status" {
				continue
			}
		case "assistant", "stream_event", "result", "control_request":
		default:
			continue
		}
		var v event
		if json.Unmarshal(raw, &v) != nil {
			return zero, &backend.Failure{Code: "invalid_" + h.Type}
		}

		if v.ID != "" && v.ID != c.id {
			return zero, &backend.Failure{Code: "wrong_session"}
		}
		switch v.Type {
		case "system":
			if v.Subtype == "compact_boundary" {
				compacted = true
				if delta != nil {
					delta(backend.CompactEnd)
				}
			}
			if v.Subtype == "status" && delta != nil && v.ID == c.id {
				if v.Status == "compacting" {
					delta(backend.CompactStart)
				} else {
					delta(backend.CompactEnd)
				}
			}
			if v.Subtype == "init" {
				if c.yolo && (v.PermissionMode != "bypassPermissions" || !containsOwnerTools(v.Tools)) {
					return zero, &backend.Failure{Code: "init_policy"}
				}
				if c.agent && (!validSet(v.Tools, c.permitted) || v.ID != c.id) || !c.agent && !validTools(c.ownerTools, v.Tools) || len(v.Servers) != 0 || (c.ownerTools && v.ID != c.id) {
					return zero, &backend.Failure{Code: "init_policy"}
				}
				c.initialized = true
			}
		case "stream_event":
			if v.Event.ContentBlock.Type == "tool_use" || v.Event.Delta.Type == "text_delta" && v.Event.Delta.Text != "" {
				started = true
			}
			if v.Event.Delta.Type == "text_delta" && delta != nil && v.ID == c.id {
				delta(v.Event.Delta.Text)
			}
		case "assistant":
			if v.ID == c.id {
				apiError := v.APIError || v.LegacyAPIError
				if v.Message.Model != "<synthetic>" && !apiError {
					lastUsage = v.Message.Usage
				}
				for _, b := range v.Message.Content {
					if b.Type == "tool_use" {
						started = true
					}
					if b.Type == "text" && v.Message.Model == "<synthetic>" && apiError {
						apiMessage = b.Text
					}
					if b.Type == "text" && !apiError {
						started = true
						if v.Message.Model != "<synthetic>" {
							backend.TextComplete(ctx, b.Text)
						}
						if strings.TrimSpace(b.Text) != "" && v.Message.Model != "<synthetic>" {
							answerModel = v.Message.Model
						}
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
			return zero, &backend.Failure{Code: "control_request"}
		case "result":
			if v.Failed != nil && *v.Failed {
				if v.ID == c.id {
					if apiMessage == "" {
						apiMessage = v.Text
					}
					if failure := classifyAPIError(apiMessage, started); failure != nil {
						return zero, failure
					}
				}
				code := "model_error"
				if v.Subtype == "error_max_turns" {
					code = "max_turns"
				}
				if strings.Contains(strings.ToLower(v.Text), "model") && (strings.Contains(strings.ToLower(v.Text), "not found") || strings.Contains(strings.ToLower(v.Text), "does not exist")) {
					code = "invalid_model"
				}
				return zero, &backend.Failure{Code: code}
			}
			if ((c.ownerTools || c.agent) && !c.initialized) || v.ID != c.id || v.Failed == nil || *v.Failed || v.Subtype != "success" || strings.TrimSpace(v.Text) == "" {
				return zero, &backend.Failure{Code: "invalid_result"}
			}
			v.Result.Compacted = compacted
			v.Result.LastUsage = lastUsage
			v.Result.Model = answerModel
			v.Result.ContextWindow = modelWindow(v.ModelUsage, answerModel)
			return v.Result, ctx.Err()
		}
	}
	if ctx.Err() != nil {
		return zero, ctx.Err()
	}
	if c.scan.Err() != nil {
		return zero, &backend.Failure{Code: "stream_read"}
	}
	return zero, &backend.Failure{Code: "stream_closed"}
}

// Only a failed result in the current session can confirm a refusal.
// Never include arbitrary provider text in the journal or Telegram.
func classifyAPIError(s string, started bool) error {
	s = strings.ToLower(strings.TrimSpace(s))
	switch {
	case strings.HasPrefix(s, "failed to refresh oauth token"), strings.HasPrefix(s, "not logged in"), strings.HasPrefix(s, "invalid api key"), strings.HasPrefix(s, "api error: 401"):
		if started {
			return &backend.Failure{Code: "auth_interrupted"}
		}
		return ErrAuthRefresh
	case strings.HasPrefix(s, "you've hit your limit"), strings.HasPrefix(s, "you’ve hit your limit"):
		if started {
			return &backend.Failure{Code: "limit_interrupted"}
		}
		return ErrLimit
	case strings.HasPrefix(s, "api error: 429"):
		return &backend.Failure{Code: "rate_limited"}
	case strings.HasPrefix(s, "api error: 5"), strings.HasPrefix(s, "api error: overloaded"):
		return &backend.Failure{Code: "provider_busy"}
	case strings.HasPrefix(s, "api error: 403"):
		return &backend.Failure{Code: "access_denied"}
	case strings.HasPrefix(s, "prompt is too long"), strings.HasPrefix(s, "context window exceeded"):
		return &backend.Failure{Code: "context_full"}
	}
	return nil
}

var WithLocalOnly = backend.WithLocalOnly
var LocalOnly = backend.LocalOnly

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

// An auxiliary model can appear alongside the final assistant model. Do not
// borrow its window. Long-context variants may include the [1m] suffix.
func modelWindow(raw json.RawMessage, model string) int64 {
	var models map[string]struct{ ContextWindow int64 }
	if json.Unmarshal(raw, &models) != nil {
		return 0
	}
	if m, ok := models[model]; ok {
		return m.ContextWindow
	}
	if model != "" {
		return models[strings.TrimSuffix(model, "[1m]")+"[1m]"].ContextWindow
	}
	if len(models) == 1 {
		for _, m := range models {
			return m.ContextWindow
		}
	}
	return 0
}
