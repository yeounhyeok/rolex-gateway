package gateway

import (
	"context"
	"fmt"
	"os"
	"rolex/internal/telegram"
	"time"
)

// One pulse per destination, even with multiple jobs or senders in a topic.
// Detached from the outbox so an action timeout cannot delay the real reply.
func (g *Engine) keepTyping(ctx context.Context, s telegram.Scope, interval time.Duration) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	dest := [2]int64{s.Chat, s.Thread}
	for ctx.Err() == nil {
		g.mu.Lock()
		if g.pulses == nil {
			g.pulses = make(map[[2]int64]time.Time)
		}
		now := time.Now()
		for k, at := range g.pulses {
			if now.Sub(at) >= interval*3/4 {
				delete(g.pulses, k)
			}
		}
		_, recent := g.pulses[dest]
		if !recent {
			g.pulses[dest] = now
		}
		g.mu.Unlock()
		if !recent {
			sub, cancel := context.WithTimeout(ctx, 2*time.Second)
			if g.policy().Allows(s, true) && g.AudienceOK(sub, s) && sub.Err() == nil {
				if err := g.Typing(sub, s); err != nil && ctx.Err() == nil {
					fmt.Fprintln(os.Stderr, "telegram typing unavailable")
				}
			}
			cancel()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
