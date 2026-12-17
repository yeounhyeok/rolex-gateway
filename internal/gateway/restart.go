package gateway

import "context"

// TryRestart runs on the delivery loop. Serialize the final idle check and
// cancellation with both intake and worker claims. Only the service manager
// starts a replacement, after this process has released the polling lock.
func (g *Engine) TryRestart(ctx context.Context, cancel context.CancelFunc) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.restartPending || g.draining || len(g.active) != 0 || ctx.Err() != nil {
		return false, nil
	}
	if idle, err := g.db.RestartIdle(); err != nil || !idle {
		return false, err
	}
	if err := g.RestartCheck(ctx); err != nil {
		return false, err
	}
	g.draining = true
	cancel()
	return true, nil
}
