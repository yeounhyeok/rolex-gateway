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
