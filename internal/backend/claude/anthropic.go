package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"rolex/internal/backend"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

const APIName = "anthropic-api"
const APIDefault = "claude-sonnet-5-5"

type API struct {
	cfg    Config
	Models []string
}

func privateValue(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, ErrAccount
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || st.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, ErrAccount
	}
	raw, err := io.ReadAll(io.LimitReader(f, 16385))
	if err != nil || len(raw) > 16384 {
		return nil, ErrAccount
	}
	return raw, nil
}

// No redirects, custom endpoints, credentials in URLs or logged response bodies.
func metadata(ctx context.Context, path string, headers map[string]string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.anthropic.com"+path, nil)
	if err != nil {
		return ErrAccount
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("User-Agent", "ROLEX-gateway/1.0")
	req.Header.Set("Accept", "application/json")
	client := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return ErrAccount
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out) != nil {
		return ErrAccount
	}
	return nil
}

var apiKeyPattern = regexp.MustCompile(`^sk-ant-[A-Za-z0-9_-]{32,240}$`)
var apiModelPattern = regexp.MustCompile(`^claude-[a-z0-9][a-z0-9.-]{2,40}$`)

func (c Config) apiSettings() string {
	// A trusted, fixed file path, never the secret or a Telegram argument.
	b, _ := json.Marshal(map[string]string{"apiKeyHelper": "/bin/cat -- '" + strings.ReplaceAll(c.apiKeyFile, "'", "'\\''") + "'"})
	return string(b)
}
func (c Config) apiKey() (string, error) {
	b, err := privateValue(c.apiKeyFile)
	key := strings.TrimSpace(string(b))
	if err != nil || !apiKeyPattern.MatchString(key) || strings.HasPrefix(key, "sk-ant-oat") {
		return "", ErrAccount
	}
	return key, nil
}

func (c Config) checkAPI(ctx context.Context) error {
	if _, err := os.Lstat(filepath.Join(c.Home, ".claude", ".credentials.json")); !os.IsNotExist(err) {
		return ErrAccount
	}
	sub, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(sub, c.Binary, "--setting-sources", "", "--settings", c.apiSettings(), "auth", "status", "--json")
	cmd.Env = c.env()
	cmd.Dir = c.Dir
	var status struct {
		LoggedIn                              bool
		AuthMethod, APIProvider, APIKeySource string
	}
	data, e := cmd.Output()
	if e != nil || json.Unmarshal(data, &status) != nil || !status.LoggedIn || status.AuthMethod != "api_key_helper" || status.APIKeySource != "apiKeyHelper" || status.APIProvider != "firstParty" {
		return ErrAccount
	}
	return nil
}

func LoadAPI(ctx context.Context, root, bin string) (API, error) {
	home, e := os.UserHomeDir()
	if e != nil || root != filepath.Join(home, ".rolex") || !filepath.IsAbs(home) || !filepath.IsAbs(bin) || os.Geteuid() == 0 {
		return API{}, ErrAccount
	}
	dir := filepath.Join(root, "accounts", APIName)
	c := Config{Home: dir, Dir: filepath.Join(dir, "work"), Binary: bin, ownerHome: home, apiKeyFile: filepath.Join(root, "anthropic.key")}
	key, e := c.apiKey()
	if e != nil {
		return API{}, ErrAccount
	}
	for _, d := range []string{root, filepath.Join(root, "accounts"), dir, c.Dir, filepath.Join(dir, ".claude")} {
		if privateDir(d, true) != nil {
			return API{}, ErrAccount
		}
	}
	if c.checkAPI(ctx) != nil {
		return API{}, ErrAccount
	}
	var body struct{ Data []struct{ ID string } }
	err := metadata(ctx, "/v1/models?limit=100", map[string]string{"x-api-key": key, "anthropic-version": "2023-06-01"}, &body)
	if err != nil {
		return API{}, ErrAccount
	}
	var models []string
	for _, m := range body.Data {
		if apiModelPattern.MatchString(m.ID) && !slices.Contains(models, m.ID) {
			models = append(models, m.ID)
		}
	}
	if len(models) == 0 {
		return API{}, ErrAccount
	}
	return API{cfg: c, Models: models}, nil
}

func (a API) Open(ctx context.Context, model, prompt, native string, resume bool) (*Client, error) {
	c := a.cfg
	if !slices.Contains(a.Models, model) || c.apiKeyFile == "" {
		return nil, ErrAccount
	}
	if _, e := c.apiKey(); e != nil || c.checkAPI(ctx) != nil {
		return nil, ErrAccount
	}
	c.Prompt, c.Model, c.LocalOnly = prompt, model, LocalOnly(ctx)
	c.Effort, _ = ctx.Value(effortKey{}).(string)
	return c.OpenAgent(native, resume)
}

type window struct {
	Utilization *float64
	ResetsAt    *time.Time `json:"resets_at"`
}
type Limits struct {
	Session window `json:"five_hour"`
	Week    window `json:"seven_day"`
}

func (w window) percent(now time.Time) (float64, bool) {
	if w.Utilization == nil || !(*w.Utilization >= 0 && *w.Utilization <= 100) || w.ResetsAt != nil && !w.ResetsAt.After(now) {
		return 0, false
	}
	return *w.Utilization, true
}

func (l Limits) load(now time.Time) backend.Load {
	a, aOK := l.Session.percent(now)
	b, bOK := l.Week.percent(now)
	// A confirmed cap is binding even when the other reading is stale.
	return backend.Load{Peak: max(a, b), Other: min(a, b), Known: aOK && bOK || a == 100 || b == 100}
}

type UsageCache struct {
	mu     sync.RWMutex
	values map[Identity]Limits
}

// Compare both accounts at one instant, even across a concurrent refresh.
func (u *UsageCache) Snapshot(ids [2]Identity) [2]backend.Load {
	u.mu.RLock()
	defer u.mu.RUnlock()
	now := time.Now()
	return [2]backend.Load{u.values[ids[0]].load(now), u.values[ids[1]].load(now)}
}

func (u *UsageCache) Summary(ids [2]Identity) string {
	u.mu.RLock()
	defer u.mu.RUnlock()
	now := time.Now()
	format := func(w window) string {
		if v, ok := w.percent(now); ok {
			return fmt.Sprintf("%g%%", v)
		}
		return "미확인"
	}
	var lines []string
	for i, id := range ids {
		l := u.values[id]
		lines = append(lines, fmt.Sprintf("Claude %d · 5시간 %s · 주간 %s", i+1, format(l.Session), format(l.Week)))
	}
	return strings.Join(lines, "\n")
}

// Read only the current access token for the enrolled CLI. The CLI alone
// owns refresh, storage and sign-in. A failed refresh clears stale readings.
func (p Pair) RefreshUsage(ctx context.Context, u *UsageCache) {
	var wg sync.WaitGroup
	var next [2]Limits
	for i, c := range p.profiles {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, e := c.probe(ctx)
			if e != nil {
				return
			}
			if fp, e := st.identity(c.Home); e != nil || fp != p.IDs[i].Fingerprint {
				return
			}
			raw, e := privateValue(filepath.Join(c.Home, ".claude", ".credentials.json"))
			var doc struct{ ClaudeAiOauth struct{ AccessToken string } }
			if e != nil || json.Unmarshal(raw, &doc) != nil || doc.ClaudeAiOauth.AccessToken == "" {
				return
			}
			var v Limits
			if metadata(ctx, "/api/oauth/usage", map[string]string{"Authorization": "Bearer " + doc.ClaudeAiOauth.AccessToken, "anthropic-beta": "oauth-2025-04-20"}, &v) == nil {
				next[i] = v
			}
		}()
	}
	wg.Wait()
	u.mu.Lock()
	defer u.mu.Unlock()
	u.values = map[Identity]Limits{p.IDs[0]: next[0], p.IDs[1]: next[1]}
}
