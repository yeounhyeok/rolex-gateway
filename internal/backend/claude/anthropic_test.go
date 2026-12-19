package claude

import (
	"context"
	guuid "github.com/google/uuid"
	"os"
	"path/filepath"
	"rolex/internal/backend"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestUsageWindows(t *testing.T) {
	small, large, full := 4.5, 80.0, 100.0
	now := time.Now()
	for _, tc := range []struct {
		l    Limits
		want backend.Load
	}{
		{Limits{}, backend.Load{}},
		{Limits{window{&small, nil}, window{&large, nil}}, backend.Load{Peak: 80, Other: 4.5, Known: true}},
		{Limits{window{&large, nil}, window{&small, nil}}, backend.Load{Peak: 80, Other: 4.5, Known: true}},
		{Limits{window{&small, nil}, window{&full, nil}}, backend.Load{Peak: 100, Other: 4.5, Known: true}},
		{Limits{window{&small, &now}, window{&full, nil}}, backend.Load{Peak: 100, Known: true}},
		{Limits{window{&full, nil}, window{}}, backend.Load{Peak: 100, Known: true}},
		{Limits{window{&small, nil}, window{&full, &now}}, backend.Load{Peak: 4.5}},
	} {
		if got := tc.l.load(now); got != tc.want {
			t.Fatal(got, tc.want)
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

func TestRankBothWindows(t *testing.T) {
	limits := func(session, week float64) Limits { return Limits{window{&session, nil}, window{&week, nil}} }
	ids := [2]Identity{{Name: "A"}, {Name: "B"}}
	for _, tc := range []struct {
		a, b Limits
		want int
	}{
		{limits(5, 90), limits(30, 40), 1},
		{limits(40, 30), limits(95, 10), 0},
		{limits(12, 10), limits(5, 12), 1},
		{limits(60, 5), limits(60, 20), 0},
		{limits(12, 10), limits(10, 12), -1},
		{limits(100, 4), limits(99, 99), 1},
		{limits(1, 100), Limits{}, 1},
		{Limits{}, limits(1, 3), -1},
		{limits(95, 55), Limits{}, 1},
	} {
		u := UsageCache{values: map[Identity]Limits{ids[0]: tc.a, ids[1]: tc.b}}
		q := u.Snapshot(ids)
		for i := range q {
			if q[i].PreferTo(q[1-i]) != (tc.want == i) {
				t.Fatal("unexpected account preference", q, tc.want)
			}
		}
	}
}

func TestQuotaThrottling(t *testing.T) {
	var cache UsageCache
	now := time.Now()
	id := Identity{"A", "alpha"}
	normal, cap := 24.0, 100.0
	reset := now.Add(time.Hour)
	cache.update(id, now, Limits{window{&normal, &reset}, window{&cap, &reset}}, true, nil)
	view := cache.Quotas([2]Identity{id, {}})
	if view[0].FiveHour.Remaining != 76 || view[0].Week.Remaining != 0 || !view[0].Week.Known || view[1].Week.Known || view[0].Week.Reset != reset {
		t.Fatal(view)
	}
	for i, d := range []time.Duration{4, 8, 16, 16} {
		tick := now.Add(time.Duration(i+1) * time.Minute)
		cache.update(id, tick, Limits{}, true, quotaThrottle{})
		if cache.checks[id].retry.Sub(tick) != d*time.Minute || !cache.current(id, tick).load(tick).Exhausted() {
			t.Fatal("throttle erased cap", i)
		}
	}
	later := now.Add(11 * time.Minute)
	if l := cache.current(id, later); l.Session.Utilization != nil || !l.load(later).Exhausted() || l.load(reset).Known {
		t.Fatal("stale limit or lost active cap")
	}
	cache.update(id, later, Limits{window{&normal, nil}, window{&normal, nil}}, true, nil)
	if !cache.checks[id].retry.IsZero() || cache.current(id, later.Add(11*time.Minute)).load(later.Add(11*time.Minute)).Known {
		t.Fatal("cache expiry")
	}
	cache.update(id, later, Limits{}, false, ErrAccount)
	if !cache.Snapshot([2]Identity{id, {}})[0].Unavailable {
		t.Fatal("unverified identity selected")
	}
	if retryDelay("700", now) != 700*time.Second || retryDelay("bad", now) != 0 {
		t.Fatal("retry-after")
	}
}
