package claude

import (
	"context"
	guuid "github.com/google/uuid"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestUsageWindows(t *testing.T) {
	small, large, full := 4.0, 80.0, 100.0
	now := time.Now()
	for _, tc := range []struct {
		l       Limits
		percent int
		valid   bool
	}{
		{Limits{}, 0, false},
		{Limits{window{&small, nil}, window{&large, nil}}, 4, true},
		{Limits{window{&small, nil}, window{&full, nil}}, 100, true},
		{Limits{window{&small, &now}, window{&full, nil}}, 0, false},
	} {
		if n, ok := tc.l.Percent(now); ok != tc.valid || n != tc.percent {
			t.Fatal(n, ok)
		}
	}
}

func TestAPISecretIsolation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "key")
	cfg := Config{apiKeyFile: path, Home: dir}
	fake := "sk-ant-" + strings.Repeat("a", 60)
	if err := os.WriteFile(path, []byte(fake), 0600); err != nil {
		t.Fatal(err)
	}
	if _, e := cfg.apiKey(); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(cfg.apiSettings()+strings.Join(cfg.env(), ""), fake) {
		t.Fatal("raw key in settings or shell")
	}
	if e := os.Chmod(path, 0644); e != nil {
		t.Fatal(e)
	}
	if _, e := cfg.apiKey(); e == nil {
		t.Fatal("world readable key accepted")
	}
	if e := os.Symlink(path, path+"link"); e != nil {
		t.Fatal(e)
	}
	cfg.apiKeyFile += "link"
	if _, e := cfg.apiKey(); e == nil {
		t.Fatal("symlink accepted")
	}
}

// Explicit local integration check. No Telegram, no real conversation text.
func TestInstalledAnthropic(t *testing.T) {
	if os.Getenv("ROLEX_ANTHROPIC_TEST") != "yes" {
		t.SkipNow()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	home, _ := os.UserHomeDir()
	root, bin := filepath.Join(home, ".rolex"), filepath.Join(home, ".local/bin/claude")
	p, e := EnrolledPair(ctx, root, bin)
	if e != nil {
		t.Fatal(e)
	}
	var usage UsageCache
	p.RefreshUsage(ctx, &usage)
	t.Log(usage.Summary(p.IDs))
	api, e := LoadAPI(ctx, root, bin)
	if e != nil || !slices.Contains(api.Models, APIDefault) {
		t.Fatal("catalog unavailable", e)
	}
	t.Log("API models", len(api.Models))
	if os.Getenv("ROLEX_ANTHROPIC_GENERATE") != "yes" {
		return
	}
	c, e := api.Open(WithLocalOnly(ctx, true), "claude-haiku-5-5", "Test only. Use no tools. Reply with the requested word.", guuid.NewString(), false)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	answer, e := c.Send(ctx, "Reply with just OK", nil)
	if e != nil || !strings.Contains(answer.Text, "OK") || len(answer.Usage) == 0 {
		t.Fatal("minimal API check failed", e)
	}
	t.Log("API confirmed", answer.Model)
}
