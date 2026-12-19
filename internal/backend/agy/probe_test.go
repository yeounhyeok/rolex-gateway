package agy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// Opt-in. Uses a separate live conversation, no Telegram and no user data.
func TestLiveMeter(t *testing.T) {
	if os.Getenv("ROLEX_AGY_PROBE") != "yes" {
		t.Skip("requires a logged-in agy CLI")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Binary: filepath.Join(home, ".local/bin/agy"), Home: home, Dir: filepath.Join(home, ".rolex/scratch/agy")}
	model := "gemini-4-hydrogen-high"
	if selected := os.Getenv("ROLEX_AGY_MODEL"); selected != "" {
		model = selected
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cfg, err = Probe(ctx, cfg, filepath.Join(home, ".rolex/agy-models.json"))
	if err != nil || !slices.Contains(cfg.Models, model) {
		t.Fatal("requested model unavailable", err)
	}
	s := &Stream{Config: cfg, Model: model}
	defer func() { s.Close() }()
	var sum tokens
	for i, name := range []string{"new", "warm", "resume"} {
		if i == 2 {
			s.Close()
			s = &Stream{Config: cfg, Model: model, Conversation: s.Conversation}
		}
		res, err := s.Send(ctx, "Test "+name+". Do not use any tools. Reply only OK.", nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s model=%s capacity=%d usage=%s window=%s cumulative=%+v", name, res.Model, res.ContextWindow, res.Usage, res.LastUsage, s.baseline)
		var u meter
		if len(res.LastUsage) == 0 || json.Unmarshal(res.Usage, &u) != nil || u.Calls == 0 {
			t.Fatal("no verified last call")
		}
		sum.Input += u.Input
		sum.Read += u.Read
		sum.Output += u.Output
		if s.baseline == nil || *s.baseline != sum {
			t.Fatal("per-turn counts no longer match CLI cumulative totals")
		}
	}
}
