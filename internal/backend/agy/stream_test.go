package agy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"rolex/internal/backend"
	"strings"
	"testing"
	"time"
)

const convID = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"

// A stand-in CLI: logs its arguments and every input line, then answers by mode.
const fakeCLI = `#!/usr/bin/python3
import json, os, sys
home = os.environ["HOME"]
mode = open(home + "/mode").read().strip()
log = open(home + "/log", "a")
log.write(json.dumps(sys.argv[1:]) + "\n"); log.flush()
cid = "` + convID + `"
perm = "request-review" if mode == "badperm" else "always-proceed"
def out(o):
    sys.stdout.write(json.dumps(o) + "\n"); sys.stdout.flush()
for line in sys.stdin:
    log.write(line); log.flush()
    out({"event": "init", "conversation_id": cid, "init": {"permission_mode": perm, "tools": []}})
    if mode == "denied":
        out({"event": "result", "result": {"conversation_id": cid, "status": "ERROR", "error": "403 PERMISSION_DENIED: This service has been disabled in this account for violation of Terms of Service"}})
        continue
    if mode == "hang":
        import time; time.sleep(30)
    if mode == "capacity":
        out({"event":"result","result":{"conversation_id":cid,"status":"ERROR","error":"503 UNAVAILABLE"}})
        continue
    out({"event": "step_update", "step_update": {"conversation_id": cid, "step_index": 1, "state": "ACTIVE", "step_type": "tool", "tool_name": "run_command"}})
    if mode == "late_capacity":
        out({"event":"result","result":{"conversation_id":cid,"status":"ERROR","error":"503 UNAVAILABLE"}})
        continue
    if mode == "partial":
        out({"event":"result","result":{"conversation_id":cid,"status":"SUCCESS","response":"fragment","finished_reason":"print_timeout"}})
        continue
    out({"event": "step_update", "step_update": {"conversation_id": cid, "step_index": 1, "state": "DONE", "step_type": "tool", "tool_name": "run_command"}})
    out({"event": "step_update", "step_update": {"conversation_id": cid, "step_index": 2, "state": "DONE", "step_type": "agent_response", "text_delta": "안녕"}})
    out({"event": "result", "result": {"conversation_id": cid, "status": "SUCCESS", "response": "안녕", "usage": {"input_tokens": 1000, "output_tokens": 20, "thinking_tokens": 5, "cache_read_tokens": 800, "total_tokens": 1025}}})
`

func setup(t *testing.T, mode string) Config {
	t.Helper()
	home := t.TempDir()
	bin := filepath.Join(home, "agy")
	if err := os.WriteFile(bin, []byte(fakeCLI), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "mode"), []byte(mode), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, ".rolex"), 0700); err != nil {
		t.Fatal(err)
	}
	return Config{Binary: bin, Home: home, Dir: home}
}

func readLog(t *testing.T, cfg Config) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(cfg.Home, "log"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestNewConversationBindsOnceAndPrefixesGuide(t *testing.T) {
	cfg := setup(t, "ok")
	var bound [][2]string
	s := &Stream{Config: cfg, Model: "gemini-4-hydrogen-low", Prompt: "너는 롤렉스", Bind: func(id, h string) error { bound = append(bound, [2]string{id, h}); return nil }}
	defer s.Close()
	var text strings.Builder
	var tools int
	res, err := s.Send(context.Background(), "안녕", func(p string) {
		if strings.HasPrefix(p, backend.ToolMark) {
			tools++
			return
		}
		text.WriteString(p)
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "안녕" || text.String() != "안녕" || tools != 1 || res.Model != "gemini-4-hydrogen-low" {
		t.Fatalf("result %+v text=%q tools=%d", res, text.String(), tools)
	}
	if len(bound) != 2 || bound[0] != [2]string{convID, ""} || bound[1][0] != convID || bound[1][1] != hashOf("너는 롤렉스") {
		t.Fatalf("bindings %v", bound)
	}
	var u map[string]int64
	if json.Unmarshal(res.Usage, &u) != nil || u["input_tokens"] != 1000 || u["cache_read_input_tokens"] != 800 || u["output_tokens"] != 20 || u["cache_creation_input_tokens"] != 0 || res.LastUsage != nil {
		t.Fatalf("usage %s", res.Usage)
	}
	lines := readLog(t, cfg)
	if !strings.Contains(lines[0], "--dangerously-skip-permissions") || !strings.Contains(lines[0], "--input-format") || strings.Contains(lines[0], "--conversation") || strings.Contains(lines[0], "mcp") {
		t.Fatalf("args %s", lines[0])
	}
	if !strings.Contains(lines[1], "[시스템 안내]") || !strings.Contains(lines[1], "너는 롤렉스") {
		t.Fatalf("input %s", lines[1])
	}
	// The same process keeps the conversation: no guide the second time.
	if _, err = s.Send(context.Background(), "또", nil); err != nil {
		t.Fatal(err)
	}
	lines = readLog(t, cfg)
	if strings.Contains(lines[2], "시스템 안내") || len(bound) != 2 {
		t.Fatalf("repeat input %s bound=%v", lines[2], bound)
	}
}

func TestResumeSkipsUnchangedGuideAndRefreshesChangedOne(t *testing.T) {
	cfg := setup(t, "ok")
	var bound [][2]string
	bind := func(id, h string) error { bound = append(bound, [2]string{id, h}); return nil }
	s := &Stream{Config: cfg, Model: "gemini-4-hydrogen-low", Prompt: "안내", Conversation: convID, PromptHash: hashOf("안내"), Bind: bind}
	if _, err := s.Send(context.Background(), "이어서", nil); err != nil {
		t.Fatal(err)
	}
	s.Close()
	lines := readLog(t, cfg)
	if !strings.Contains(lines[0], "--conversation") || !strings.Contains(lines[0], convID) || strings.Contains(lines[1], "시스템 안내") || len(bound) != 0 {
		t.Fatalf("log %v bound=%v", lines, bound)
	}
	s = &Stream{Config: cfg, Model: "gemini-4-hydrogen-low", Prompt: "새 안내", Conversation: convID, PromptHash: hashOf("안내"), Bind: bind}
	defer s.Close()
	if _, err := s.Send(context.Background(), "다시", nil); err != nil {
		t.Fatal(err)
	}
	lines = readLog(t, cfg)
	if !strings.Contains(lines[3], "[시스템 안내 갱신]") || len(bound) != 1 || bound[0][1] != hashOf("새 안내") {
		t.Fatalf("log %v bound=%v", lines, bound)
	}
}

func TestSuspensionStopsEveryLaterCall(t *testing.T) {
	cfg := setup(t, "denied")
	s := &Stream{Config: cfg, Model: "gemini-4-hydrogen-low"}
	_, err := s.Send(context.Background(), "hi", nil)
	s.Close()
	var f *backend.Failure
	if !errors.As(err, &f) || f.Code != "access_denied" || !Blocked(cfg.Home) {
		t.Fatalf("err=%v blocked=%v", err, Blocked(cfg.Home))
	}
	before := len(readLog(t, cfg))
	next := &Stream{Config: cfg, Model: "gemini-4-hydrogen-low"}
	if _, err = next.Send(context.Background(), "again", nil); !errors.Is(err, backend.ErrAccount) {
		t.Fatalf("err=%v", err)
	}
	if len(readLog(t, cfg)) != before {
		t.Fatal("CLI was started after a suspension")
	}
	if _, err = Probe(context.Background(), cfg, filepath.Join(cfg.Home, "cache")); !errors.Is(err, backend.ErrAccount) {
		t.Fatalf("probe err=%v", err)
	}
}

func TestInitPolicyRejectsWrongPermissionMode(t *testing.T) {
	cfg := setup(t, "badperm")
	s := &Stream{Config: cfg, Model: "gemini-4-hydrogen-low"}
	defer s.Close()
	_, err := s.Send(context.Background(), "hi", nil)
	var f *backend.Failure
	if !errors.As(err, &f) || f.Code != "init_policy" {
		t.Fatalf("err=%v", err)
	}
}

func TestCancelKillsProcessWithoutReplay(t *testing.T) {
	cfg := setup(t, "hang")
	s := &Stream{Config: cfg, Model: "gemini-4-hydrogen-low"}
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := s.Send(ctx, "hi", nil)
	s.Close()
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("err=%v after %s", err, time.Since(start))
	}
	if n := len(readLog(t, cfg)); n != 2 {
		t.Fatalf("log lines %d", n)
	}
}

func TestInvalidInputsNeverStartTheCLI(t *testing.T) {
	cfg := setup(t, "ok")
	for _, s := range []*Stream{
		{Config: cfg, Model: "Bad Model"},
		{Config: cfg, Model: "gemini-4-hydrogen-low", Conversation: "../etc"},
		{Config: Config{Binary: "agy", Home: cfg.Home, Dir: cfg.Dir}, Model: "gemini-4-hydrogen-low"},
	} {
		if _, err := s.Send(context.Background(), "hi", nil); !errors.Is(err, backend.ErrAccount) {
			t.Fatalf("err=%v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(cfg.Home, "log")); err == nil {
		t.Fatal("CLI started")
	}
}

func TestParseModels(t *testing.T) {
	got := parseModels("Fetching available models...\ngemini-4-neon-high\tGemini 4 Neon (High)\nclaude-opus-5-5-low\tClaude\nBad Id\tx\ngemini-4-neon-high\tdup\n")
	if len(got) != 2 || got[0] != "gemini-4-neon-high" || got[1] != "claude-opus-5-5-low" {
		t.Fatalf("%v", got)
	}
}

func TestCatalogTracksInstalledCLI(t *testing.T) {
	cfg := setup(t, "ok")
	cache := filepath.Join(cfg.Home, "cache")
	write := func(values string) {
		t.Helper()
		data := "#!/bin/sh\necho call >> \"$HOME/count\"\nprintf '" + values + "'\n"
		if e := os.WriteFile(cfg.Binary, []byte(data), 0700); e != nil {
			t.Fatal(e)
		}
	}
	check := func(id string, calls int) {
		t.Helper()
		c, e := Probe(context.Background(), cfg, cache)
		b, _ := os.ReadFile(filepath.Join(cfg.Home, "count"))
		if e != nil || len(c.Models) != 1 || c.Models[0] != id || strings.Count(string(b), "call") != calls {
			t.Fatalf("%v %v %s", e, c.Models, b)
		}
	}
	write("gemini-4-hydrogen-high\\tHydrogen\\n")
	check("gemini-4-hydrogen-high", 1)
	check("gemini-4-hydrogen-high", 1)
	write("gemini-helium-high\\tHelium\\n")
	check("gemini-helium-high", 2)
	check("gemini-helium-high", 2)
	if _, err := Refresh(context.Background(), cfg, cache); err != nil {
		t.Fatal(err)
	}
	check("gemini-helium-high", 3)
	for _, effort := range []string{"low", "medium", "high", "xhigh"} {
		if contextWindow("gemini-helium-"+effort) != 1048576 {
			t.Fatal(effort)
		}
	}
	if contextWindow("gemini-helium-unknown") != 0 {
		t.Fatal("assumed unknown capacity")
	}
}
