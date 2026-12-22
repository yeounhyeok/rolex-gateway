package main

import (
	"context"
	"os"
	"path/filepath"
	"rolex/internal/backend/claude"
	"rolex/internal/gateway"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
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
	db, err := store.Open(filepath.Join(t.TempDir(), "preview"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	g := gateway.New(db, nil, nil)
	defer g.Close()
	g.SetModelHook("opus", nil)
	g.UpdateModels(b.subs, b.codex, b.agy, b.api)
	for _, provider := range []string{"claude", "codex", "api", "agy"} {
		menu, err := g.Picker(telegram.Scope{Bot: "test", Kind: "dm", Chat: 1, Sender: 1}, "/model", 1, provider+":0")
		if err != nil {
			t.Error(provider, err)
			continue
		}
		seen := map[string]bool{}
		var labels []string
		for _, row := range menu.Keys {
			for _, key := range row {
				if !strings.Contains(key.Data, ":m:") {
					continue
				}
				label := strings.TrimPrefix(key.Text, "✓ ")
				if strings.Contains(label, "최신") || seen[label] {
					t.Error(provider, "ambiguous button")
				}
				seen[label] = true
				labels = append(labels, label)
			}
		}
		if len(labels) == 0 || strings.Contains(menu.Text, "최신") {
			t.Error(provider, "missing version labels")
		}
		t.Log(provider, strings.Join(labels, " / "))
	}
	for source, n := range map[string]int{"subscription1": len(b.subs[0].Models), "subscription2": len(b.subs[1].Models), "codex": len(b.codex.Models), "agy": len(b.agy.Models), "api": len(b.api.Models)} {
		t.Log(source, n)
		if n == 0 {
			t.Error(source, "list unavailable")
		}
	}
}
