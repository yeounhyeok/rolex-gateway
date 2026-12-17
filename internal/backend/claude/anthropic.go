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

func (l Limits) Percent(now time.Time) (int, bool) {
	for _, w := range []window{l.Session, l.Week} {
		if w.Utilization == nil || *w.Utilization < 0 || *w.Utilization > 100 || w.ResetsAt != nil && !w.ResetsAt.After(now) {
			return 0, false
		}
	}
	if *l.Week.Utilization >= 100 {
		return 100, true
	}
	return int(*l.Session.Utilization), true
}

type UsageCache struct {
	mu     sync.RWMutex
	values map[Identity]Limits
}

func (u *UsageCache) Percent(id Identity) (int, bool) {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.values[id].Percent(time.Now())
}

func (u *UsageCache) Summary(ids [2]Identity) string {
	u.mu.RLock()
	defer u.mu.RUnlock()
	var lines []string
	for i, id := range ids {
		l := u.values[id]
		if _, ok := l.Percent(time.Now()); ok {
			lines = append(lines, fmt.Sprintf("Claude %d · 5시간 %.0f%% · 주간 %.0f%%", i+1, *l.Session.Utilization, *l.Week.Utilization))
		} else {
			lines = append(lines, fmt.Sprintf("Claude %d · 사용률 미확인", i+1))
		}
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
