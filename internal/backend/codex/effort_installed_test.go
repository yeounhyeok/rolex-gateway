package codex

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestInstalledReasoning(t *testing.T) {
	if os.Getenv("ROLEX_CATALOG_TEST") != "yes" {
		t.SkipNow()
	}
	home, _ := os.UserHomeDir()
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	c, e := Probe(ctx, Config{Home: home, Dir: filepath.Join(home, ".rolex/scratch/codex"), Binary: filepath.Join(home, ".nvm/versions/node/v22.22.0/bin/codex")})
	if e != nil {
		t.Fatal(e)
	}
	rpc, err := c.start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rpc.close()
	stop := context.AfterFunc(ctx, rpc.kill)
	defer stop()
	windows := rpc.windows(c)
	for _, m := range c.Models {
		limit := compactLimit(windows[m].usable)
		t.Log(m, windows[m], limit)
		if limit == 0 || limit != windows[m].usable*3/4 || limit > 193536 {
			t.Errorf("unverified compaction for %s", m)
		}
		if !slices.Contains(c.Efforts[m], "high") {
			t.Error("high absent")
		}
	}
}
