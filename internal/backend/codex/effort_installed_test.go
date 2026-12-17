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
	for _, m := range c.Models {
		t.Log(m, c.Efforts[m])
		if !slices.Contains(c.Efforts[m], "high") {
			t.Error("high absent")
		}
	}
}
