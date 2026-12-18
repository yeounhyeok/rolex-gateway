package codex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMeterIncludesCompaction(t *testing.T) {
	s := &Stream{Config: Config{Home: t.TempDir()}, Thread: "00000000-0000-0000-0000-000000000011"}
	dir := filepath.Join(s.Config.Home, ".codex", "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s.path = filepath.Join(dir, "rollout-x-"+s.Thread+".jsonl")
	rpc := json.RawMessage(`{"total":{"inputTokens":8432316},"modelContextWindow":258400}`)
	record := obj{"type": "token_usage_record", "payload": obj{"thread_id": s.Thread, "turn_id": "t", "usage": counts{Input: 92821, Cached: 92148, Output: 177, Total: 92998}, "turn_token_usage": counts{Input: 2835148, Cached: 2724675, Output: 20798, Total: 2855946}, "thread_token_usage": counts{Input: 8629248, Cached: 8361229, Output: 53899, Total: 8683147}}}
	line, _ := json.Marshal(record)
	data := string(line) + "\n" + `{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t","last_agent_message":"private"}}` + "\n"
	for _, bad := range []string{string(line), strings.Replace(data, s.Thread, "other", 1), strings.ReplaceAll(data, `"t"`, `"wrong"`), strings.Replace(data, "92148", "99999", 1)} {
		if ledgerStats([]byte(bad), s.Thread, "t", rpc) != nil {
			t.Fatal("unrelated or incomplete ledger accepted")
		}
	}
	if err := os.WriteFile(s.path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	var partial []byte
	observer := WithInterrupted(cancelled, func(step []byte) { partial = step })
	s.interrupted(observer, "other")
	if len(partial) > 0 {
		t.Fatal("accepted unrelated partial usage")
	}
	if err := os.WriteFile(s.path, line, 0600); err != nil {
		t.Fatal(err)
	}
	s.interrupted(observer, "t")
	var observed struct{ InputTokens, CachedInputTokens, OutputTokens int }
	if json.Unmarshal(partial, &observed) != nil || observed.InputTokens != 2835148 || observed.CachedInputTokens != 2724675 || observed.OutputTokens != 20798 {
		t.Fatal("bad interrupted counters")
	}
	if err := os.WriteFile(s.path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	b := s.metered(context.Background(), "t", rpc)
	var m struct {
		Total, Turn, RpcTotal struct{ InputTokens, OutputTokens int }
		ModelContextWindow    int
	}
	if json.Unmarshal(b, &m) != nil || m.Total.InputTokens != 8629248 || m.Turn.InputTokens != 2835148 || m.Turn.OutputTokens != 20798 || m.RpcTotal.InputTokens != 8432316 || m.ModelContextWindow != 258400 || strings.Contains(string(b), "private") {
		t.Fatal(string(b))
	}
	s.path = filepath.Join(s.Config.Home, "outside-"+s.Thread+".jsonl")
	if err := os.WriteFile(s.path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if string(s.metered(context.Background(), "t", rpc)) != string(rpc) {
		t.Fatal("read outside sessions")
	}
}
