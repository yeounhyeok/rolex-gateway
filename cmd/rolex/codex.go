package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"rolex/internal/backend/codex"
	"strings"
	"time"
)

// Use the same local login across restarts. Never accept a binary path, an
// account or a thread id from Telegram. No credentials are copied into ROLEX.
func installedCodex(ctx context.Context, home, root string) codex.Config {
	dir := filepath.Join(root, "scratch", "codex")
	if os.MkdirAll(dir, 0700) != nil || !safeTestDir(dir) {
		return codex.Config{}
	}
	bin := filepath.Join(home, ".nvm/versions/node/v22.22.0/bin/codex")
	check, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	cfg, e := codex.Probe(check, codex.Config{Home: home, Dir: dir, Binary: bin})
	if e != nil {
		return codex.Config{}
	}
	path := filepath.Join(root, "codex-identity")
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600); err == nil {
		_, err = fmt.Fprintln(f, cfg.Identity)
		if f.Close() != nil || err != nil {
			return codex.Config{}
		}
	}
	b, e := privateTestFile(path)
	if e != nil || strings.TrimSpace(string(b)) != cfg.Identity {
		return codex.Config{}
	}
	return cfg
}
