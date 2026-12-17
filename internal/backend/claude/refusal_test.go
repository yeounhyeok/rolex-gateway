package claude

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
{"type":"system","subtype":"task_notification","message":"background completed"}
{"type":"user","message":{"content":"<task-notification>background</task-notification>"}}
{"type":"user","message":{"content":[{"type":"tool_result","content":"raw output"}]}}
{"type":"result","session_id":"` + id + `","is_error":false,"subtype":"success","result":"OK"}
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
	r, e := c.Send(context.Background(), "test", func(string) { t.Error("echo or progress leak") })
	if e != nil || r.Text != "OK" {
		t.Fatal("task notification dropped active turn", e)
	}
}
