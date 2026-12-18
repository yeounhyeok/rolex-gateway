package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"time"
)

// The RPC total on some CLI versions omits the compaction request. The
// provider ledger includes it in both the per-turn and thread counters.
// Read only a bounded tail of the exact rollout returned by this app-server.
type counts struct {
	Input     int64 `json:"input_tokens"`
	Cached    int64 `json:"cached_input_tokens"`
	Write     int64 `json:"cache_write_input_tokens"`
	Output    int64 `json:"output_tokens"`
	Reasoning int64 `json:"reasoning_output_tokens"`
	Total     int64 `json:"total_tokens"`
}

func (u counts) valid() bool {
	return u.Input > 0 && u.Input <= 1<<50 && u.Cached >= 0 && u.Cached <= u.Input &&
		u.Write >= 0 && u.Write <= u.Input && u.Output > 0 && u.Output <= 1<<50 &&
		u.Reasoning >= 0 && u.Reasoning <= u.Output && u.Total == u.Input+u.Output
}
func (u counts) covers(v counts) bool {
	return u.Input >= v.Input && u.Cached >= v.Cached && u.Input-u.Cached >= v.Input-v.Cached && u.Output >= v.Output
}
func (u counts) rpc() obj {
	return obj{"inputTokens": u.Input, "cachedInputTokens": u.Cached, "cacheWriteInputTokens": u.Write,
		"outputTokens": u.Output, "reasoningOutputTokens": u.Reasoning, "totalTokens": u.Total}
}

func ledgerStats(data []byte, thread, turn string, stats json.RawMessage) map[string]json.RawMessage {
	return ledgerCounters(data, thread, turn, stats, false)
}

func ledgerCounters(data []byte, thread, turn string, stats json.RawMessage, partial bool) map[string]json.RawMessage {
	// A completed marker prevents adopting an intermediate tool call while
	// the writer is flushing. Never keep prompts, command data or paths.
	complete := false
	for len(data) > 0 {
		split := bytes.LastIndexByte(data, '\n')
		line := data[split+1:]
		data = data[:max(0, split)]
		if !bytes.Contains(line, []byte("token_usage_record")) && !bytes.Contains(line, []byte("task_complete")) {
			continue
		}
		var event struct {
			Type    string
			Payload struct {
				Type   string
				Thread string `json:"thread_id"`
				Turn   string `json:"turn_id"`
				Last   counts `json:"usage"`
				Step   counts `json:"turn_token_usage"`
				Total  counts `json:"thread_token_usage"`
			}
		}
		// An omitted cache field means unmeasured, not a zero cache hit.
		event.Payload.Last.Cached, event.Payload.Step.Cached, event.Payload.Total.Cached = -1, -1, -1
		if json.Unmarshal(line, &event) != nil || event.Payload.Turn != turn {
			continue
		}
		p := event.Payload
		if event.Type == "event_msg" && p.Type == "task_complete" {
			complete = true
			continue
		}
		if (!complete && !partial) || event.Type != "token_usage_record" || p.Thread != thread {
			continue
		}
		if !p.Last.valid() || !p.Step.valid() || !p.Total.valid() || !p.Total.covers(p.Step) || !p.Step.covers(p.Last) {
			return nil
		}
		m := map[string]json.RawMessage{}
		if len(stats) > 0 && (json.Unmarshal(stats, &m) != nil || m == nil) {
			return nil
		}
		if old, ok := m["total"]; ok {
			m["rpcTotal"] = old
		}
		for k, v := range map[string]any{"total": p.Total.rpc(), "turn": p.Step.rpc(), "last": p.Last.rpc(), "turnId": turn} {
			m[k], _ = json.Marshal(v)
		}
		return m
	}
	return nil
}

type onInterrupt struct{}

// The stream can outlive a request. Keep the observer on the exact Send,
// never on the pooled stream or the closure that first opened it.
func WithInterrupted(ctx context.Context, observe func([]byte)) context.Context {
	return context.WithValue(ctx, onInterrupt{}, observe)
}

func (s *Stream) interrupted(ctx context.Context, turn string) {
	observe, _ := ctx.Value(onInterrupt{}).(func([]byte))
	if ctx.Err() == nil || observe == nil || turn == "" {
		return
	}
	f, err := s.ledger()
	if err != nil {
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	size := info.Size()
	b := make([]byte, min(size, 2<<20))
	if _, err = f.ReadAt(b, size-int64(len(b))); err != nil {
		return
	}
	if counters := ledgerCounters(b, s.Thread, turn, nil, true); counters != nil {
		observe(counters["turn"])
	}
}

func (s *Stream) metered(ctx context.Context, turn string, stats json.RawMessage) json.RawMessage {
	f, err := s.ledger()
	if err != nil {
		return stats
	}
	defer f.Close()
	var size int64
	for _, delay := range []time.Duration{0, 10, 30, 80, 150} {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return stats
			case <-time.After(delay * time.Millisecond):
			}
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			break
		}
		if info.Size() == size {
			continue
		}
		size = info.Size()
		for _, limit := range []int64{32 << 10, 2 << 20} {
			b := make([]byte, min(size, limit))
			if _, err = f.ReadAt(b, size-int64(len(b))); err != nil {
				break
			}
			if m := ledgerStats(b, s.Thread, turn, stats); m != nil {
				m["prefixKey"], _ = json.Marshal(s.prefixKey)
				m["completedAt"], _ = json.Marshal(time.Now().Unix())
				m["forked"], _ = json.Marshal(s.forked)
				v, _ := json.Marshal(m)
				return v
			}
			if size <= limit {
				break
			}
		}
	}
	return stats
}
