package codex

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"rolex/internal/backend"
)

var errUnauthorized = errors.New("Codex authentication rejected")

// Only inspect structured app-server failures, never turn text or tool output.
func unauthorized(raw json.RawMessage) bool {
	var v struct {
		Code           int
		Message        string
		CodexErrorInfo json.RawMessage
	}
	if json.Unmarshal(raw, &v) != nil {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(v.Message))
	return v.Code == 401 || string(v.CodexErrorInfo) == `"unauthorized"` ||
		strings.Contains(msg, "401 unauthorized") || strings.HasPrefix(msg, "your access token could not be refreshed") ||
		strings.HasPrefix(msg, "authentication token has expired")
}

// Shared across conversations using the same enrolled Config. Force only
// after an explicit rejection, never on every model start or quota check.
type refreshGate struct {
	mu   sync.Mutex
	last time.Time
}

func (cfg Config) renew(c *client) bool {
	g := cfg.refresh
	if g == nil || cfg.Identity == "" || !g.mu.TryLock() {
		return false
	}
	defer g.mu.Unlock()
	if time.Since(g.last) < 2*time.Minute {
		return false
	}
	g.last = time.Now()
	timer := time.AfterFunc(12*time.Second, c.kill)
	defer timer.Stop()
	return c.readIdentity(true) == cfg.Identity
}

func (s *Stream) authFailure() error {
	if s.Config.renew(s.c) {
		return &backend.Failure{Code: "codex_refreshed"}
	}
	return &backend.Failure{Code: "codex_auth"}
}
