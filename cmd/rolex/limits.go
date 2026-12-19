package main

import (
	"context"
	"fmt"
	"os"
	"rolex/internal/backend"
	"rolex/internal/backend/agy"
	"rolex/internal/backend/claude"
	"rolex/internal/backend/codex"
	"rolex/internal/gateway"
	"rolex/internal/telegram"
	"sync"
	"time"
)

// Let the CLI clients maintain their own logins without generating model
// turns. No credential file access and no fallback to a different provider.
func maintainLogins(ctx context.Context, c codex.Config, a agy.Config) {
	tick := time.NewTicker(30 * time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			check, cancel := context.WithTimeout(ctx, 25*time.Second)
			var wg sync.WaitGroup
			wg.Go(func() {
				q := c.Quota(check)
				if c.Identity != "" && !q.FiveHour.Known && !q.Week.Known {
					fmt.Fprintln(os.Stderr, "Codex quota check unavailable")
				}
			})
			wg.Go(func() {
				q, _ := a.Quota(check)
				if a.Identity != "" && !q.FiveHour.Known && !q.Week.Known {
					fmt.Fprintln(os.Stderr, "agy quota check unavailable")
				}
			})
			wg.Wait()
			cancel()
		}
	}
}

// Refresh the display on authenticated status requests. The router owns
// Claude's rate-limited cache. A broken provider leaves only its own rows blank.
func liveLimits(pair claude.Pair, usage *claude.UsageCache, c codex.Config, a agy.Config) func(context.Context) backend.QuotaReport {
	var mu sync.Mutex
	var latest backend.QuotaReport
	var checked time.Time
	return func(parent context.Context) backend.QuotaReport {
		mu.Lock()
		defer mu.Unlock()
		if time.Since(checked) > 8*time.Second && parent.Err() == nil {
			ctx, cancel := context.WithTimeout(parent, 14*time.Second)
			defer cancel()
			var wg sync.WaitGroup
			wg.Go(func() { pair.RefreshUsage(ctx, usage) })
			wg.Go(func() { latest.Codex = c.Quota(ctx) })
			wg.Go(func() { latest.Gemini, latest.Partner = a.Quota(ctx) })
			wg.Wait()
			checked = time.Now()
		}
		latest.Claude = usage.Quotas(pair.IDs)
		return latest
	}
}

// No CLI work on the Telegram polling or delivery loops. Only the verified
// message is edited; never send a second message if an edit fails.
func editQuota(parent context.Context, g *gateway.Engine, wire pickerWire, s telegram.Scope, id, seq int64, resets bool) {
	ctx, cancel := context.WithTimeout(parent, 23*time.Second)
	defer cancel()
	menu, err := g.QuotaMenu(ctx, s, seq, resets)
	if err != nil {
		return
	}
	if err = wire.EditMenu(ctx, s, id, menu); err != nil {
		fmt.Fprintln(os.Stderr, "quota menu edit failed")
	}
}
