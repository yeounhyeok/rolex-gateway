package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"rolex/internal/backend/agy"
	"rolex/internal/backend/claude"
	"rolex/internal/backend/codex"
	"rolex/internal/gateway"
	"rolex/internal/store"
	"sync"
	"time"
)

type modelBatch struct {
	subs  [2]claude.Catalog
	codex codex.Config
	agy   agy.Config
	api   claude.API
}

// The startup path can use the agy disk cache. Menu and timer refreshes
// always ask the installed CLI, including when its executable did not change.
func readModels(ctx context.Context, pair claude.Pair, home, root string, fresh bool) (b modelBatch) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	wg.Go(func() { b.subs = pair.Models(ctx) })
	wg.Go(func() { b.codex = installedCodex(ctx, home, root) })
	wg.Go(func() { b.agy = loadAgy(ctx, home, root, fresh) })
	wg.Go(func() { b.api, _ = claude.LoadAPI(ctx, root, filepath.Join(home, ".local/bin/claude")) })
	wg.Wait()
	return b
}

type modelSync struct {
	mu      sync.Mutex
	running chan struct{}
	load    func(context.Context) modelBatch
}

// Coalesce overlapping opens and timer ticks. The result is published before
// any menu is rendered. No model or Telegram I/O runs under the gateway lock.
func (s *modelSync) start(parent context.Context, g *gateway.Engine) <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running != nil {
		return s.running
	}
	done := make(chan struct{})
	s.running = done
	go func() {
		ctx, cancel := context.WithTimeout(parent, 8*time.Second)
		defer cancel()
		b := s.load(ctx)
		if parent.Err() == nil {
			g.UpdateModels(b.subs, b.codex, b.agy, b.api)
			fmt.Fprintf(os.Stderr, "ROLEX model refresh: claude=%d/%d codex=%d agy=%d api=%d (zero keeps previous list)\n",
				len(b.subs[0].Models), len(b.subs[1].Models), len(b.codex.Models), len(b.agy.Models), len(b.api.Models))
		}
		s.mu.Lock()
		s.running = nil
		close(done)
		s.mu.Unlock()
	}()
	return done
}

// Only edit the original message. It has no buttons until the bounded
// refresh finishes, so an old result cannot replace a user's selection.
func editModels(ctx context.Context, done <-chan struct{}, g *gateway.Engine, wire pickerWire, d store.Delivery, id int64) {
	select {
	case <-ctx.Done():
		return
	case <-done:
	}
	sub, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	menu, err := g.ModelMenu(sub, d.Scope, d.Command, d.Seq)
	if err != nil || wire.EditMenu(sub, d.Scope, id, menu) != nil {
		fmt.Fprintln(os.Stderr, "model menu edit unavailable")
	}
}
