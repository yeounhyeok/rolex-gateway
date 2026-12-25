package agy

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"rolex/internal/backend"
)

// agy print mode accepts only text. ACP uses the same local conversation IDs
// and accepts typed audio and images. Open it only for a recording turn.
type mediaRPC struct {
	in  *json.Encoder
	out *bufio.Scanner
	id  int
}

type acpUpdate struct {
	SessionID string
	Update    struct {
		SessionUpdate, ToolCallID string
		Content                   struct{ Type, Text string }
	}
}

func (c *mediaRPC) call(method string, params any, result any, update func(acpUpdate)) error {
	c.id++
	if err := c.in.Encode(map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method, "params": params}); err != nil {
		return backend.ErrProtocol
	}
	for c.out.Scan() {
		var msg struct {
			ID     *int
			Method string
			Result json.RawMessage
			Error  *struct{ Message string }
		}
		if json.Unmarshal(c.out.Bytes(), &msg) != nil {
			return backend.ErrProtocol
		}
		if msg.ID != nil {
			// Never grant a new capability via a server-initiated request.
			if msg.Method != "" || *msg.ID != c.id {
				return backend.ErrProtocol
			}
			if msg.Error != nil {
				return &acpError{msg.Error.Message}
			}
			if json.Unmarshal(msg.Result, result) != nil {
				return backend.ErrProtocol
			}
			return nil
		}
		// session/load replays old messages. Only the active prompt is live.
		if update != nil && msg.Method == "session/update" {
			var v struct{ Params acpUpdate }
			if json.Unmarshal(c.out.Bytes(), &v) != nil {
				return backend.ErrProtocol
			}
			update(v.Params)
		}
	}
	return backend.ErrProtocol
}

type acpError struct{ reason string }

func (e *acpError) Error() string { return "Antigravity media request failed" }

func (s *Stream) mediaTurn(ctx context.Context, path, content, hash string, guide bool, delta func(string)) (backend.Result, error) {
	var zero backend.Result
	cfg := s.Config
	if !filepath.IsAbs(cfg.Binary) || !filepath.IsAbs(cfg.Dir) || !modelPattern.MatchString(s.Model) || (s.Conversation != "" && !idPattern.MatchString(s.Conversation)) || !filepath.IsAbs(path) {
		return zero, backend.ErrAccount
	}
	var typ, mime string
	switch filepath.Base(path) {
	case "voice.png":
		typ, mime = "image", "image/png"
	case "sound.wav":
		typ, mime = "audio", "audio/wav"
	case "sound.mp3":
		typ, mime = "audio", "audio/mpeg"
	default:
		return zero, backend.ErrProtocol
	}
	if typ == "audio" && !strings.HasPrefix(s.Model, "gemini-") {
		return zero, backend.ErrProtocol
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 || len(data) > 10<<20 {
		return zero, backend.ErrProtocol
	}

	cmd := exec.Command(cfg.Binary, "acp", "--dangerously-skip-permissions")
	cmd.Dir, cmd.Env = cfg.Dir, cfg.env()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		return zero, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return zero, err
	}
	if err = cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return zero, err
	}
	kill := func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = out.Close() }
	stop := context.AfterFunc(ctx, kill)
	defer func() {
		_ = in.Close()
		timer := time.AfterFunc(2*time.Second, kill)
		_ = cmd.Wait()
		timer.Stop()
		stop()
	}()
	c := mediaRPC{in: json.NewEncoder(in), out: bufio.NewScanner(out)}
	c.out.Buffer(nil, 32<<20)
	var init struct {
		AgentCapabilities struct {
			LoadSession        bool
			PromptCapabilities struct{ Audio, Image bool }
		}
	}
	if err = c.call("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": struct{}{}}, &init, nil); err != nil {
		return zero, err
	}
	cap := init.AgentCapabilities
	if typ == "audio" && !cap.PromptCapabilities.Audio || typ == "image" && !cap.PromptCapabilities.Image {
		return zero, s.fail("unsupported_media")
	}
	method, params := "session/new", map[string]any{"cwd": cfg.Dir, "mcpServers": []any{}}
	if s.Conversation != "" {
		if !cap.LoadSession {
			return zero, backend.ErrProtocol
		}
		method = "session/load"
		params["sessionId"] = s.Conversation
	}
	var session struct {
		SessionID string
		Models    struct{ AvailableModels []struct{ ModelID string } }
	}
	if err = c.call(method, params, &session, nil); err != nil {
		return zero, err
	}
	id := session.SessionID
	if !idPattern.MatchString(id) || s.Conversation != "" && id != s.Conversation {
		return zero, backend.ErrProtocol
	}
	if !slices.ContainsFunc(session.Models.AvailableModels, func(m struct{ ModelID string }) bool { return m.ModelID == s.Model }) {
		return zero, s.fail("invalid_model")
	}
	if err = c.call("session/set_model", map[string]string{"sessionId": id, "modelId": s.Model}, &struct{}{}, nil); err != nil {
		return zero, err
	}
	if s.Conversation == "" && s.Bind != nil {
		if err = s.Bind(id, ""); err != nil {
			return zero, err
		}
	}
	s.id = id
	prompt := []map[string]string{{"type": "text", "text": content}, {"type": typ, "mimeType": mime, "data": base64.StdEncoding.EncodeToString(data)}}
	var result struct {
		StopReason string
		Usage      struct{ InputTokens, OutputTokens, CachedReadTokens, CachedWriteTokens int64 }
	}
	var answer strings.Builder
	seen := map[string]bool{}
	emit := func(v acpUpdate) {
		if v.SessionID != id {
			return
		}
		u := v.Update
		switch u.SessionUpdate {
		case "agent_message_chunk":
			if u.Content.Type == "text" && u.Content.Text != "" {
				answer.WriteString(u.Content.Text)
				if delta != nil {
					delta(u.Content.Text)
				}
			}
		case "tool_call":
			if !seen[u.ToolCallID] {
				seen[u.ToolCallID] = true
				if delta != nil {
					delta(backend.ToolMark + "🔧 도구 실행")
				}
			}
		}
	}
	if err = c.call("session/prompt", map[string]any{"sessionId": id, "prompt": prompt}, &result, emit); err != nil {
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		if e, ok := err.(*acpError); ok {
			return zero, s.classify(e.reason)
		}
		return zero, err
	}
	text := answer.String()
	if result.StopReason != "end_turn" || strings.TrimSpace(text) == "" {
		return zero, s.fail("invalid_result")
	}
	if guide && s.Bind != nil {
		if err = s.Bind(id, hash); err != nil {
			return zero, err
		}
	}
	backend.TextComplete(ctx, text)
	usage, last := s.measure(ctx, content, text, counters{})
	u := result.Usage
	if len(usage) == 0 && u.InputTokens > 0 && u.OutputTokens > 0 {
		usage = meter{tokens: tokens{Input: u.InputTokens, Output: u.OutputTokens, Read: u.CachedReadTokens, Write: u.CachedWriteTokens}, Tools: len(seen)}.stats()
	}
	s.Conversation, s.PromptHash = id, hash
	return backend.Result{Text: text, Model: s.Model, Usage: usage, LastUsage: last, ContextWindow: contextWindow(s.Model)}, ctx.Err()
}
