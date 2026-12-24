package agy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var ErrCapacityRefused = errors.New("agy capacity refusal before execution")

// Both result.usage and PLANNER_RESPONSE count uncached and cached input
// separately. Only the former is cumulative over the entire conversation.
type counters struct {
	Input  *int64 `json:"input_tokens"`
	Read   *int64 `json:"cache_read_tokens"`
	Output *int64 `json:"output_tokens"`
}

type tokens struct {
	Input  int64 `json:"input_tokens"`
	Read   int64 `json:"cache_read_input_tokens"`
	Output int64 `json:"output_tokens"`
	Write  int64 `json:"cache_creation_input_tokens"`
}

func (c counters) values() *tokens {
	for _, v := range []*int64{c.Input, c.Read, c.Output} {
		if v == nil || *v < 0 || *v > 1<<43 {
			return nil
		}
	}
	return &tokens{Input: *c.Input, Read: *c.Read, Output: *c.Output}
}

type meter struct {
	tokens
	Version  int `json:"agy_version"`
	Calls    int `json:"model_calls,omitempty"`
	Tools    int `json:"tool_calls,omitempty"`
	Capacity int `json:"capacity_errors,omitempty"`
}

func (m meter) stats() json.RawMessage {
	m.Version = 2
	b, _ := json.Marshal(m)
	return b
}

type step struct {
	counters
	Index                                *int `json:"step_index"`
	Type, Source, Status, Model, Content string
	Tools                                []json.RawMessage `json:"tool_calls"`
	Error                                int               `json:"error_code"`
}

type measurement struct {
	meter
	last     tokens
	answer   string
	rejected bool
}

// Work backwards in growing chunks. Short messages in a long conversation
// usually need only one 64 KiB read. Never scan the entire history on each turn.
func lastTurn(f *os.File, size int64) []byte {
	const limit = 8 << 20
	end := size
	var tail []byte
	for chunk := int64(65536); end > 0 && len(tail) < limit; chunk *= 2 {
		n := min(end, chunk, int64(limit-len(tail)))
		start := end - n
		buf := make([]byte, int(n)+len(tail))
		if _, err := f.ReadAt(buf[:n], start); err != nil {
			return nil
		}
		copy(buf[n:], tail)
		// Match a top-level user event, never a string in tool output.
		for i := bytes.LastIndexByte(buf, '\n'); i >= 0; {
			j := bytes.LastIndexByte(buf[:i], '\n')
			if j < 0 && start > 0 {
				break
			}
			line := buf[j+1 : i]
			if bytes.Contains(line, []byte(`"USER_INPUT"`)) {
				var header struct{ Type string }
				if json.Unmarshal(line, &header) == nil && header.Type == "USER_INPUT" {
					return buf[j+1:]
				}
			}
			if j < 0 {
				break
			}
			i = j
		}
		tail, end = buf, start
	}
	return nil
}

// Read a bounded suffix from this CLI conversation only. Older or partial
// turns cannot supply either a window size or evidence of a refusal.
func (s *Stream) latest(content string) (measurement, bool) {
	if !idPattern.MatchString(s.id) {
		return measurement{}, false
	}
	f, err := os.OpenInRoot(filepath.Join(s.Config.Home, ".gemini", "antigravity-cli", "brain"), filepath.Join(s.id, ".system_generated/logs/transcript_full.jsonl"))
	if err != nil {
		return measurement{}, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return measurement{}, false
	}
	data := lastTurn(f, info.Size())
	if len(data) == 0 {
		return measurement{}, false
	}
	return parseTurn(data, content, s.Model)
}

func parseTurn(data []byte, content, model string) (measurement, bool) {
	scan := bufio.NewScanner(bytes.NewReader(data))
	scan.Buffer(make([]byte, 65536), len(data)+1)
	want := "<USER_REQUEST>\n" + strings.TrimSpace(content) + "\n</USER_REQUEST>"
	var m measurement
	var parts []string
	matched := false
	next := 0
	for scan.Scan() {
		var v step
		if json.Unmarshal(scan.Bytes(), &v) != nil || v.Index == nil {
			return measurement{}, false
		}
		if v.Type == "USER_INPUT" {
			if matched {
				return measurement{}, false
			}
			matched = v.Source == "USER_EXPLICIT" && v.Status == "DONE" && strings.HasPrefix(v.Content, want)
			m = measurement{rejected: true}
			next = *v.Index + 1
			continue
		}
		if !matched {
			return measurement{}, false
		}
		if *v.Index != next {
			return measurement{}, false
		}
		next++
		switch v.Type {
		case "PLANNER_RESPONSE":
			n := v.values()
			if v.Source != "MODEL" || v.Status != "DONE" || v.Model != model || n == nil || n.Input+n.Read == 0 || n.Output == 0 {
				return measurement{}, false
			}
			m.rejected = false
			m.Input += n.Input
			m.Output += n.Output
			m.Read += n.Read
			m.Calls++
			m.Tools += len(v.Tools)
			m.last = *n
			m.answer = strings.TrimSpace(v.Content)
			if len(v.Tools) > 0 {
				m.answer = ""
			} else if m.answer != "" {
				// result.response joins assistant messages across intermediate
				// tool calls. Neither tool output nor thinking is reply text.
				parts = append(parts, v.Content)
			}
		case "ERROR_MESSAGE":
			if v.Source == "SYSTEM" && v.Status == "DONE" && v.Error == 503 {
				m.Capacity++
			} else {
				m.rejected = false
			}
			m.answer = ""
		case "SYSTEM_MESSAGE":
			if v.Source != "SYSTEM" {
				m.rejected = false
			}
		default:
			m.rejected = false
			m.answer = ""
		}
	}
	// Keep the terminal-response requirement even when an earlier part
	// happened to match. Never count a trailing tool or error as a result.
	if m.answer != "" && len(parts) > 1 {
		m.answer = strings.TrimSpace(strings.Join(parts, "\n"))
	}
	return m, matched && scan.Err() == nil
}

func (s *Stream) refused(content string) bool {
	m, ok := s.latest(content)
	return ok && m.rejected && m.Capacity > 0
}

func (s *Stream) measure(ctx context.Context, content, answer string, raw counters) (json.RawMessage, json.RawMessage) {
	prev := s.baseline
	s.baseline = raw.values()
	if s.Conversation == "" {
		prev = &tokens{}
	}
	// The transcript can be flushed just after the result event.
	for _, delay := range []time.Duration{0, 25 * time.Millisecond, 75 * time.Millisecond} {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return nil, nil
			case <-time.After(delay):
			}
		}
		if m, ok := s.latest(content); ok && m.Calls > 0 && m.answer != "" && m.answer == strings.TrimSpace(answer) {
			last, _ := json.Marshal(m.last)
			return m.stats(), last
		}
	}
	// Missing transcript: difference two known cumulative readings. Never
	// guess a baseline on resume or use a multi-call delta as the window.
	if now := s.baseline; prev != nil && now != nil {
		d := tokens{Input: now.Input - prev.Input, Read: now.Read - prev.Read, Output: now.Output - prev.Output}
		if d.Input >= 0 && d.Read >= 0 && d.Input+d.Read > 0 && d.Output > 0 {
			return meter{tokens: d}.stats(), nil
		}
	}
	return nil, nil
}
