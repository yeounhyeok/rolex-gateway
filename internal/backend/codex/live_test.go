package codex

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInstalledCodex(t *testing.T) {
	if os.Getenv("ROLEX_CODEX_TEST") != "yes" {
		t.SkipNow()
	}
	h, _ := os.UserHomeDir()
	bin, e := exec.LookPath("codex")
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	dir := t.TempDir()
	cfg, e := Probe(ctx, Config{Binary: bin, Home: h, Dir: dir})
	if e != nil {
		t.Fatal(e)
	}
	t.Log(cfg.Default, len(cfg.Models))
	var id string
	for i, question := range []string{"Remember the word citrus. In your current temporary directory, run exactly this one shell command: printf 'probe' > probe.txt . Do not access other files. Reply only OK.", "What was the word I asked you to remember? No tools. Answer only the word."} {
		s := &Stream{Config: cfg, Model: cfg.Default, Prompt: "Follow the user's limited test prompt. No network, other commands or other files.", Thread: id, Bind: func(key string) error { id = key; return nil }}
		r, e := s.Send(ctx, question, nil)
		s.Close()
		if e != nil {
			t.Fatal(i, e)
		}
		if i == 0 {
			b, err := os.ReadFile(filepath.Join(dir, "probe.txt"))
			if err != nil || string(b) != "probe" {
				t.Fatal("shell probe failed")
			}
		} else if !strings.Contains(strings.ToLower(r.Text), "citrus") {
			t.Fatal("resume failed")
		}
		t.Log("verified turn", i, "usage", len(r.Usage) > 0)
	}
}
