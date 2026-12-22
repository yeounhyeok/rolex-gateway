package main

import (
	"context"
	"os"
	"path/filepath"
	"rolex/internal/backend/claude"
	"rolex/internal/gateway"
	"sync/atomic"
	"testing"
	"time"
)

func TestCoalesceModelRefresh(t *testing.T) {
	gate := make(chan struct{})
	var count atomic.Int32
	s := modelSync{load: func(ctx context.Context) modelBatch {
		count.Add(1)
		select {
		case <-gate:
		case <-ctx.Done():
		}
		return modelBatch{}
	}}
	g := &gateway.Engine{}
	first := s.start(context.Background(), g)
	second := s.start(context.Background(), g)
	close(gate)
	<-first
	if first != second || count.Load() != 1 {
		t.Fatal("concurrent refresh")
	}
	<-s.start(context.Background(), g)
	if count.Load() != 2 {
		t.Fatal("subsequent open skipped")
	}
}

// Explicit metadata-only verification. Never send a prompt or open Telegram.
func TestInstalledModelLists(t *testing.T) {
	if os.Getenv("ROLEX_MODEL_LISTS_TEST") != "yes" {
		t.SkipNow()
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(home, ".rolex")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	p, err := claude.EnrolledPair(ctx, root, filepath.Join(home, ".local/bin/claude"))
	if err != nil {
		t.Fatal(err)
	}
	b := readModels(ctx, p, home, root, true)
	for source, n := range map[string]int{"subscription1": len(b.subs[0].Models), "subscription2": len(b.subs[1].Models), "codex": len(b.codex.Models), "agy": len(b.agy.Models), "api": len(b.api.Models)} {
		t.Log(source, n)
		if n == 0 {
			t.Error(source, "list unavailable")
		}
	}
}
