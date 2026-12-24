package agy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"rolex/internal/backend"
	"slices"
	"strings"
	"testing"
)

const inputStep = `{"type":"USER_INPUT","source":"USER_EXPLICIT","status":"DONE","step_index":2,"content":"<USER_REQUEST>\nrequest\n</USER_REQUEST>\n<metadata>"}` + "\n"
const errorStep = `{"type":"ERROR_MESSAGE","source":"SYSTEM","status":"DONE","step_index":3,"error_code":503}` + "\n"
const toolStep = `{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","step_index":4,"model":"gemini-test","input_tokens":1500,"cache_read_tokens":4000,"output_tokens":77,"tool_calls":[{},{}]}` + "\n"
const finalStep = `{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","step_index":5,"model":"gemini-test","input_tokens":320,"cache_read_tokens":5300,"output_tokens":123,"content":"OK\n"}` + "\n"

func testLog(t *testing.T, data string) *Stream {
	t.Helper()
	cfg := setup(t, "ok")
	dir := filepath.Join(cfg.Home, ".gemini/antigravity-cli/brain", convID, ".system_generated/logs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "transcript_full.jsonl"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return &Stream{Config: cfg, Model: "gemini-test", id: convID, Conversation: convID}
}
func TestMeterSumsOnlyCurrentCalls(t *testing.T) {
	s := testLog(t, strings.Replace(inputStep, "request", "other", 1)+finalStep+inputStep+errorStep+toolStep+finalStep)
	if !slices.Contains(s.Config.env(), "AGY_CLI_AUTO_COMPACT_OVERRIDE=206438") {
		t.Fatal("missing model-specific override")
	}
	raw, last := s.measure(context.Background(), "request", "OK", counters{})
	var u meter
	var v tokens
	if json.Unmarshal(raw, &u) != nil || json.Unmarshal(last, &v) != nil || u.Version != 2 || u.Input != 1820 || u.Read != 9300 || u.Output != 200 || u.Tools != 2 || u.Calls != 2 || u.Capacity != 1 || v.Input != 320 || v.Read != 5300 {
		t.Fatalf("total %s last %s", raw, last)
	}
}
func TestMeterIncompleteAndMismatchedTurns(t *testing.T) {
	for _, bad := range []string{
		inputStep + errorStep + finalStep,
		inputStep + errorStep + toolStep + strings.Replace(finalStep, "320", "-320", 1),
		inputStep + errorStep + toolStep + strings.Replace(finalStep, "gemini-test", "gemini-other", 1),
		inputStep + errorStep + toolStep + strings.Replace(finalStep, "5300", "null", 1),
		inputStep + errorStep + toolStep + finalStep + strings.Replace(inputStep, "request", "other", 1),
		inputStep + errorStep + toolStep + finalStep + "{",
	} {
		s := testLog(t, bad)
		if _, ok := s.latest("request"); ok {
			t.Fatal("trusted a bad record")
		}
	}
}

func TestMeterMultipleAssistantPartsOnColdResume(t *testing.T) {
	part := strings.Replace(strings.Replace(finalStep, "OK\\n", "working", 1), ":5,", ":3,", 1)
	s := testLog(t, inputStep+part+toolStep+finalStep)
	raw, last := s.measure(context.Background(), "request", "working\nOK\n", counters{})
	var u meter
	var tail tokens
	if json.Unmarshal(raw, &u) != nil || json.Unmarshal(last, &tail) != nil ||
		u.Calls != 3 || u.Tools != 2 || u.Output != 323 || u.Input != 2140 ||
		u.Read != 14600 || tail.Input != 320 || tail.Output != 123 {
		t.Fatalf("split reply counters %s last %s", raw, last)
	}
	for _, invalid := range []string{"OK", "working", "other\nOK", "OK\nworking"} {
		if u, v := s.measure(context.Background(), "request", invalid, counters{}); u != nil || v != nil {
			t.Fatal("accepted mismatched or incomplete answer", invalid)
		}
	}
}
func TestMissingLogUsesOnlyKnownDelta(t *testing.T) {
	s := &Stream{Config: setup(t, "ok"), Conversation: convID, id: convID}
	for i, n := range [][3]int64{{2000, 18000, 250}, {2100, 23000, 300}, {500, 0, 5}} {
		raw, last := s.measure(context.Background(), "request", "OK", counters{&n[0], &n[1], &n[2]})
		if last != nil || (raw != nil) != (i == 1) {
			t.Fatalf("invalid baseline/window %d %s %s", i, raw, last)
		}
		var u meter
		if i == 1 && (json.Unmarshal(raw, &u) != nil || u.Input != 100 || u.Read != 5000 || u.Output != 50 || u.Calls != 0) {
			t.Fatalf("bad delta %s", raw)
		}
	}
}
func TestCapacityRefusalRequiresMatchingPreExecutionRecord(t *testing.T) {
	s := testLog(t, inputStep+errorStep)
	if !s.refused("request") || s.refused("different") || testLog(t, inputStep+errorStep+toolStep).refused("request") || testLog(t, inputStep+strings.Replace(errorStep, "503", "429", 1)).refused("request") {
		t.Fatal("unsafe capacity classification")
	}
}

func TestStreamRefusalsAndPartialResultsNeverReplay(t *testing.T) {
	for _, mode := range []string{"capacity", "late_capacity", "partial"} {
		s := testLog(t, inputStep+errorStep)
		if err := os.WriteFile(filepath.Join(s.Config.Home, "mode"), []byte(mode), 0600); err != nil {
			t.Fatal(err)
		}
		res, err := s.Send(context.Background(), "request", nil)
		s.Close()
		if err == nil || res.Text != "" || errors.Is(err, ErrCapacityRefused) != (mode == "capacity") || len(readLog(t, s.Config)) != 2 {
			t.Fatalf("%s unexpected result %q %v", mode, res.Text, err)
		}
		var f *backend.Failure
		if mode == "late_capacity" && (!errors.As(err, &f) || f.Code != "capacity") {
			t.Fatal(err)
		}
	}
}

func TestMeterLargeToolResultAndStrictAnswerMatch(t *testing.T) {
	tool := strings.Replace(toolStep, "1500", "1500,\"content\":\""+strings.Repeat("x", 128<<10)+"\"", 1)
	s := testLog(t, inputStep+errorStep+tool+finalStep)
	if m, ok := s.latest("request"); !ok || m.Calls != 2 {
		t.Fatal("large turn missed")
	}
	if u, last := s.measure(context.Background(), "request", "unrelated", counters{}); u != nil || last != nil {
		t.Fatal("mismatched answer")
	}
}
