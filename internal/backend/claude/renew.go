package claude

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

func (c Config) credentialPath() string {
	return filepath.Join(c.Home, ".claude", ".credentials.json")
}

type access struct {
	AccessToken string
	ExpiresAt   int64
}

func (c Config) access() (access, error) {
	raw, err := privateValue(c.credentialPath())
	var doc struct{ ClaudeAiOauth access }
	if err != nil || json.Unmarshal(raw, &doc) != nil || doc.ClaudeAiOauth.AccessToken == "" || doc.ClaudeAiOauth.ExpiresAt <= 0 {
		return access{}, ErrAccount
	}
	return doc.ClaudeAiOauth, nil
}

func (c Config) lease(mode int) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(c.Home, "worker.lease"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, ErrAccount
	}
	if err = syscall.Flock(int(f.Fd()), mode|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// auth status may exit while the CLI is still refreshing. Keep an isolated
// CLI alive through startup without ever writing a user turn, resuming a
// session, or invoking a tool. Only the CLI knows how to rotate its token.
func (c Config) renewIfDue(ctx context.Context, old access) {
	if time.Until(time.UnixMilli(old.ExpiresAt)) > 4*time.Minute || ctx.Err() != nil {
		return
	}
	lease, err := c.lease(syscall.LOCK_SH)
	if err != nil {
		return
	}
	defer lease.Close()
	if now, e := c.access(); e != nil || now.ExpiresAt != old.ExpiresAt {
		return
	}
	cmd := exec.Command(c.Binary, "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--tools", "", "--strict-mcp-config", "--disable-slash-commands", "--no-session-persistence", "--setting-sources", "", "--system-prompt", "")
	cmd.Dir, cmd.Env = c.Dir, c.env()
	in, err := cmd.StdinPipe()
	if err != nil {
		return
	}
	defer in.Close()
	if cmd.Start() != nil {
		return
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	check := time.NewTicker(300 * time.Millisecond)
	defer check.Stop()
	wait, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
loop:
	for {
		select {
		case <-done:
			return
		case <-wait.Done():
			break loop
		case <-check.C:
			if a, err := c.access(); err == nil && a.ExpiresAt > old.ExpiresAt {
				break loop
			}
		}
	}
	_ = in.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_ = cmd.Process.Kill()
		<-done
	}
}
