package claude

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"rolex/internal/backend"
	"slices"
	"testing"
)

func TestRejectOnlyBeforeTool(t *testing.T) {
	for _, tool := range []bool{false, true} {
		root := t.TempDir()
		bin := filepath.Join(root, "fake")
		id := "db697ee4-e07e-4424-a19b-08703936f57c"
		script := "#!/bin/sh\nread x\n"
		if tool {
			script += "echo '" + `{"type":"assistant","session_id":"` + id + `","message":{"content":[{"type":"tool_use","name":"Read"}]}}` + "'\n"
		}
		script += "echo '" + `{"type":"result","session_id":"` + id + `","is_error":true,"result":"Failed to refresh OAuth token: busy"}` + "'\n"
		if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
			t.Fatal(e)
		}
		c, e := (Config{Binary: bin, Home: root, Dir: root, Prompt: "test", Model: "fake"}).Open(id, false)
		if e != nil {
			t.Fatal(e)
		}
		_, e = c.Send(context.Background(), "hello", nil)
		c.Close()
		if errors.Is(e, ErrAuthRefresh) == tool {
			t.Fatalf("tool=%t classified %v", tool, e)
		}
	}
}

func TestResumeIgnoresBackgroundNotifications(t *testing.T) {
	dir := t.TempDir()
	id := "db697ee4-e07e-4424-a19b-08703936f57c"
	bin := filepath.Join(dir, "stub")
	script := `#!/bin/sh
read input
cat <<'END'
{"type":"system","subtype":"status","status":"compacting","session_id":"` + id + `","parent_tool_use_id":"child"}
{"type":"system","subtype":"status","status":"compacting","session_id":"` + id + `"}
{"type":"system","subtype":"compact_boundary","session_id":"` + id + `"}
{"type":"system","subtype":"task_notification","message":"background completed"}
{"type":"user","message":{"content":"<task-notification>background</task-notification>"}}
{"type":"user","message":{"content":[{"type":"tool_result","content":"raw output"}]}}
{"type":"assistant","session_id":"` + id + `","message":{"model":"claude-sonnet-5-5","usage":{"input_tokens":120},"content":[{"type":"text","text":"OK"}]}}
{"type":"assistant","session_id":"` + id + `","parent_tool_use_id":"child","message":{"model":"claude-haiku-5-5","content":[{"type":"text","text":"child answer"}]}}
{"type":"result","session_id":"` + id + `","is_error":false,"subtype":"success","result":"OK","modelUsage":{"claude-sonnet-5-5":{"contextWindow":1000000},"claude-haiku-5-5":{"contextWindow":200000}}}
END
`
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	c, e := (Config{Binary: bin, Home: dir, Dir: dir, Prompt: "test", Model: "fixture"}).Open(id, true)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	var events []string
	r, e := c.Send(context.Background(), "test", func(v string) { events = append(events, v) })
	if !r.Compacted || !slices.Equal(events, []string{backend.CompactStart, backend.CompactEnd}) {
		t.Fatal("unexpected system events", events)
	}
	if e != nil || r.Text != "OK" || r.Model != "claude-sonnet-5-5" || r.ContextWindow != 1000000 || string(r.LastUsage) != `{"input_tokens":120}` {
		t.Fatal("task notification dropped active turn", e)
	}
}
