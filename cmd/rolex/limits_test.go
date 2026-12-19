package main

import (
	"context"
	"os"
	"path/filepath"
	"rolex/internal/backend"
	"rolex/internal/backend/claude"
	"testing"
	"time"
)

// Opt-in account metadata check only. Never send a Telegram or model turn.
func TestInstalledQuotaSources(t *testing.T) {
	if os.Getenv("ROLEX_LIMITS_TEST") != "yes" {
		t.SkipNow()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	h, _ := os.UserHomeDir()
	root := filepath.Join(h, ".rolex")
	p, e := claude.EnrolledPair(ctx, root, filepath.Join(h, ".local/bin/claude"))
	if e != nil {
		t.Fatal(e)
	}
	read := liveLimits(p, new(claude.UsageCache), installedCodex(ctx, h, root), installedAgy(ctx, h, root))
	start := time.Now()
	q := read(ctx)
	t.Log("lookup", time.Since(start))
	for name, v := range map[string]backend.QuotaWindows{"Codex": q.Codex, "Gemini": q.Gemini, "Claude/GPT": q.Partner, "Claude 1": q.Claude[0], "Claude 2": q.Claude[1]} {
		if !v.FiveHour.Known || !v.Week.Known {
			t.Errorf("%s unavailable", name)
			continue
		}
		t.Logf("%s remaining 5h %.1f%% week %.1f%%", name, v.FiveHour.Remaining, v.Week.Remaining)
	}
	if q != read(ctx) {
		t.Fatal("not coalesced")
	}
}
