package codex

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Compaction can preserve complete user messages. Only exact input_text
// blocks count, never assistant quotations, tool output, or a summary.
type retainedItem struct {
	Type, Role string
	Content    []struct{ Type, Text string }
}

func (item retainedItem) add(to map[[32]byte]bool) {
	if item.Type != "message" || item.Role != "user" {
		return
	}
	for _, v := range item.Content {
		if v.Type == "input_text" && v.Text != "" {
			to[sha256.Sum256([]byte(v.Text))] = true
		}
	}
}

func retainedInputs(data []byte, turn string) map[[32]byte]bool {
	// Scan backwards to the matching turn start. The last replacement wins;
	// include any user input after it (e.g. pre-turn compression).
	proofs := make(map[[32]byte]bool)
	done, found := false, false
	for len(data) > 0 {
		i := bytes.LastIndexByte(data, '\n')
		line := data[i+1:]
		data = data[:max(0, i)]
		if len(line) == 0 {
			continue
		}
		var e struct {
			Type    string
			Payload json.RawMessage
		}
		if json.Unmarshal(line, &e) != nil {
			return nil
		}
		switch e.Type {
		case "event_msg":
			var msg struct {
				Type string
				Turn string `json:"turn_id"`
			}
			if json.Unmarshal(e.Payload, &msg) != nil {
				return nil
			}
			switch msg.Type {
			case "task_complete":
				if done || msg.Turn != turn {
					return nil
				}
				done = true
			case "task_started":
				if done && found && msg.Turn == turn {
					return proofs
				}
				return nil
			case "turn_aborted":
				return nil
			}
		case "compacted":
			if !done {
				return nil
			}
			if found {
				continue
			}
			var r struct {
				Items []json.RawMessage `json:"replacement_history"`
			}
			if json.Unmarshal(e.Payload, &r) != nil || len(r.Items) == 0 {
				return nil
			}
			for _, raw := range r.Items {
				var item retainedItem
				if json.Unmarshal(raw, &item) == nil {
					item.add(proofs)
				}
			}
			found = true
		case "response_item":
			if done && !found {
				var item retainedItem
				if json.Unmarshal(e.Payload, &item) == nil {
					item.add(proofs)
				}
			}
		case "thread_rollback":
			return nil
		}
	}
	return nil
}

func (s *Stream) ledger() (*os.File, error) {
	dir := filepath.Join(s.Config.Home, ".codex", "sessions")
	rel, err := filepath.Rel(dir, s.path)
	if err != nil || !filepath.IsLocal(rel) || !strings.HasSuffix(rel, "-"+s.Thread+".jsonl") {
		return nil, os.ErrInvalid
	}
	return os.OpenInRoot(dir, rel)
}
func (s *Stream) retained(turn string) map[[32]byte]bool {
	f, err := s.ledger()
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	size := info.Size()
	b := make([]byte, min(size, 4<<20))
	if _, err = f.ReadAt(b, size-int64(len(b))); err != nil {
		return nil
	}
	return retainedInputs(b, turn)
}
