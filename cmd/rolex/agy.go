package main

import (
	"context"
	"os"
	"path/filepath"
	"rolex/internal/backend/agy"
	"time"
)

// Use the same local CLI login across restarts. Never accept a binary path or a
// conversation id from Telegram, and never read the CLI's credential files.
// An empty config (missing CLI, no model list, or a recorded suspension) keeps
// the backend hidden.
func installedAgy(ctx context.Context, home, root string) agy.Config {
	return loadAgy(ctx, home, root, false)
}

func loadAgy(ctx context.Context, home, root string, fresh bool) agy.Config {
	dir := filepath.Join(root, "scratch", "agy")
	if os.MkdirAll(dir, 0700) != nil || !safeTestDir(dir) {
		return agy.Config{}
	}
	check, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	probe := agy.Probe
	if fresh {
		probe = agy.Refresh
	}
	cfg, e := probe(check, agy.Config{Home: home, Dir: dir, Binary: filepath.Join(home, ".local/bin/agy")}, filepath.Join(root, "agy-models.json"))
	if e != nil {
		if agy.Blocked(home) {
			return agy.Config{Home: home}
		}
		return agy.Config{}
	}
	return cfg
}
