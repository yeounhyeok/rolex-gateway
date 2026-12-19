package claude

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"rolex/internal/backend"
	"slices"
	"strings"
	"testing"
)

// Claude Code's stream-json uses snake_case, while the persisted transcript
// uses camelCase. Neither message is evidence that a tool actually ran.
func TestStreamAPIError(t *testing.T) {
	const id = "db697ee4-e07e-4424-a19b-08703936f57c"
	for _, tc := range []struct {
		before, field, message string
		want                   error
		code                   string
	}{
		{"", "is_api_error_message", "Failed to refresh OAuth token: busy", ErrAuthRefresh, ""},
		{"", "isApiErrorMessage", "Not logged in · Please run /login", ErrAuthRefresh, ""},
		{"", "is_api_error_message", "You've hit your limit", ErrLimit, ""},
		{"", "is_api_error_message", "API Error: 503 private detail", nil, "provider_busy"},
		{`{"type":"assistant","message":{"model":"sonnet","content":[{"type":"text","text":"Not logged in"}]}}`, "is_api_error_message", "Not logged in", nil, "auth_interrupted"},
		{`{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"tool_use"}}}`, "is_api_error_message", "Not logged in", nil, "auth_interrupted"},
		{`{"type":"stream_event","event":{"delta":{"type":"text_delta","text":"x"}}}`, "is_api_error_message", "Failed to refresh OAuth token: busy", nil, "auth_interrupted"},
		{`{"type":"assistant","message":{"content":[{"type":"tool_use"}]}}`, "is_api_error_message", "You've hit your limit", nil, "limit_interrupted"},
	} {
		body := fmt.Sprintf(`{"type":"assistant","session_id":"%s","%s":true,"message":{"model":"<synthetic>","content":[{"type":"text","text":"%s"}]}}
{"type":"result","session_id":"%s","is_error":true,"subtype":"success","result":"%s"}
`, id, tc.field, tc.message, id, tc.message)
		if tc.before != "" {
			body = strings.Replace(tc.before, "{", `{"session_id":"`+id+`",`, 1) + "\n" + body
		}
		dir := t.TempDir()
		bin := filepath.Join(dir, "cli")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\nread x\ncat <<'END'\n"+body+"END\n"), 0700); err != nil {
			t.Fatal(err)
		}
		c, err := (Config{Binary: bin, Home: dir, Dir: dir, Prompt: "test", Model: "fake"}).Open(id, false)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Send(context.Background(), "hello", nil)
		c.Close()
		var failure *backend.Failure
		if tc.want != nil && !errors.Is(err, tc.want) || tc.code != "" && (!errors.As(err, &failure) || failure.Code != tc.code) {
			t.Errorf("%s %s after %s: %v", tc.field, tc.message, tc.before, err)
		}
	}
}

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
