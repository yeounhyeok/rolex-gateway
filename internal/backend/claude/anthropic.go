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
	"strconv"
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

type quotaThrottle struct{ wait time.Duration }

func (quotaThrottle) Error() string { return "Claude quota lookup throttled" }

func retryDelay(header string, now time.Time) time.Duration {
	if sec, err := strconv.ParseUint(header, 10, 32); err == nil {
		return time.Duration(sec) * time.Second
	}
	if at, err := http.ParseTime(header); err == nil && at.After(now) {
		return at.Sub(now)
	}
	return 0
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
	if path == "/api/oauth/usage" && resp.StatusCode == http.StatusTooManyRequests {
		return quotaThrottle{retryDelay(resp.Header.Get("Retry-After"), time.Now())}
	}
	if path == "/api/oauth/usage" && resp.StatusCode == http.StatusUnauthorized {
		return ErrAuthRefresh
	}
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
	models, err := apiModels(func(path string, page *modelPage) error {
		return metadata(ctx, path, map[string]string{"x-api-key": key, "anthropic-version": "2023-06-01"}, page)
	})
	if err != nil {
		return API{}, err
	}
	return API{cfg: c, Models: models}, nil
}

type modelPage struct {
	Data []struct{ ID string }
	More bool   `json:"has_more"`
	Last string `json:"last_id"`
}

func apiModels(fetch func(string, *modelPage) error) ([]string, error) {
	const first = "/v1/models?limit=100"
	path := first
	var models []string
	seen := make(map[string]bool)
	for {
		var page modelPage
		if fetch(path, &page) != nil {
			return nil, ErrAccount
		}
		for _, m := range page.Data {
			if apiModelPattern.MatchString(m.ID) && !slices.Contains(models, m.ID) {
				models = append(models, m.ID)
			}
		}
		if !page.More {
			break
		}
		if !apiModelPattern.MatchString(page.Last) || seen[page.Last] || len(seen) >= 20 {
			return nil, ErrAccount
		}
		seen[page.Last] = true
		path = first + "&after_id=" + page.Last
	}
	if len(models) == 0 {
		return nil, ErrAccount
	}
	return models, nil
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
	refresh   sync.Mutex
	attempted time.Time
	mu        sync.RWMutex
	values    map[Identity]Limits
	checks    map[Identity]quotaCheck
	holds     map[Identity]refusalHold
}

type refusalHold struct {
	until time.Time
	limit bool
}

// Do not replay the turn. A negative signal from the model applies to
// future allocations even when an older metadata poll completes later.
func (u *UsageCache) Refused(id Identity, limit bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.holds == nil {
		u.holds = make(map[Identity]refusalHold)
	}
	u.holds[id] = refusalHold{time.Now().Add(3 * time.Minute), limit}
}

type quotaCheck struct {
	observed, retry     time.Time
	expiry              time.Time
	backoff             time.Duration
	cached, unavailable bool
}

func (c quotaCheck) invalid(now time.Time) bool {
	return c.unavailable || !c.expiry.IsZero() && !c.expiry.After(now)
}

// A short outage must not erase a known cap. Normal readings expire
// independently of the reset boundaries checked by window.percent.
func (u *UsageCache) current(id Identity, now time.Time) Limits {
	l, c := u.values[id], u.checks[id]
	if !c.observed.IsZero() && now.Sub(c.observed) >= 10*time.Minute {
		for _, w := range []*window{&l.Session, &l.Week} {
			if value, ok := w.percent(now); !ok || value < 100 || w.ResetsAt == nil {
				*w = window{}
			}
		}
	}
	return l
}

func (u *UsageCache) update(id Identity, now time.Time, next Limits, verified bool, err error) {
	if u.values == nil {
		u.values = make(map[Identity]Limits)
	}
	if u.checks == nil {
		u.checks = make(map[Identity]quotaCheck)
	}
	c := u.checks[id]
	switch {
	case !verified || err == ErrAuthRefresh:
		delete(u.values, id)
		c = quotaCheck{unavailable: true}
	case err == nil:
		u.values[id] = next
		c = quotaCheck{observed: now}
	default:
		c.cached, c.unavailable = true, false
		if throttle, ok := err.(quotaThrottle); ok {
			c.backoff = min(16*time.Minute, max(4*time.Minute, c.backoff*2))
			c.retry = now.Add(max(c.backoff, throttle.wait))
		}
	}
	u.checks[id] = c
}

// Compare both accounts at one instant, even across a concurrent refresh.
func (u *UsageCache) Snapshot(ids [2]Identity) [2]backend.Load {
	u.mu.RLock()
	defer u.mu.RUnlock()
	now := time.Now()
	var loads [2]backend.Load
	for i, id := range ids {
		loads[i] = u.current(id, now).load(now)
		loads[i].Unavailable = u.checks[id].invalid(now) || u.holds[id].until.After(now)
	}
	return loads
}

func (u *UsageCache) Quotas(ids [2]Identity) (result [2]backend.QuotaWindows) {
	u.mu.RLock()
	defer u.mu.RUnlock()
	now := time.Now()
	convert := func(w window) backend.QuotaWindow {
		used, ok := w.percent(now)
		if !ok {
			return backend.QuotaWindow{}
		}
		var reset time.Time
		if w.ResetsAt != nil {
			reset = *w.ResetsAt
		}
		return backend.Remaining(100-used, reset)
	}
	for i, id := range ids {
		l := u.current(id, now)
		result[i] = backend.QuotaWindows{FiveHour: convert(l.Session), Week: convert(l.Week), Observed: u.checks[id].observed}
		if hold := u.holds[id]; hold.until.After(now) && hold.limit {
			result[i].Notice = "요청 제한 · 배정 대기"
		} else if u.checks[id].invalid(now) || hold.until.After(now) {
			result[i].Notice = "인증 갱신 대기"
		} else if u.checks[id].retry.After(now) && !l.load(now).Known {
			result[i].Notice = "한도 조회 대기"
		}
	}
	return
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
		l, c := u.current(id, now), u.checks[id]
		suffix := ""
		if c.invalid(now) {
			suffix = " · 로그인 확인 필요"
		} else if c.cached && l.load(now).Known {
			suffix = fmt.Sprintf(" · %d분 전 조회", int(now.Sub(c.observed).Minutes()))
		} else if c.retry.After(now) {
			suffix = " · 조회 대기"
		}
		lines = append(lines, fmt.Sprintf("Claude %d · 5시간 %s · 주간 %s%s", i+1, format(l.Session), format(l.Week), suffix))
	}
	return strings.Join(lines, "\n")
}

// The CLI owns automatic rotation. Only its current access token is needed
// for the quota endpoint. Back off separately for each login.
func (p Pair) RefreshUsage(ctx context.Context, u *UsageCache) {
	// A status refresh and the routing poll may arrive together. Avoid
	// duplicate calls and respect each account's independent retry window.
	if !u.refresh.TryLock() {
		return
	}
	defer u.refresh.Unlock()
	if time.Since(u.attempted) < time.Minute || ctx.Err() != nil {
		return
	}
	u.attempted = time.Now()
	var wg sync.WaitGroup
	var next [2]Limits
	var expiry [2]time.Time
	var verified, skip, busy [2]bool
	var failures [2]error
	u.mu.RLock()
	for i, id := range p.IDs {
		skip[i] = time.Now().Before(u.checks[id].retry)
	}
	u.mu.RUnlock()
	for i, c := range p.profiles {
		wg.Add(1)
		go func() {
			defer wg.Done()
			guard, err := c.lease(syscall.LOCK_SH)
			if err != nil {
				busy[i] = err == syscall.EWOULDBLOCK
				return
			}
			defer guard.Close()
			token, e := c.access()
			if e != nil {
				return
			}
			// Short interactive /status deadlines must not interrupt a
			// renewal. Leave it to the independent two-minute poll.
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 25*time.Second {
				c.renewIfDue(ctx, token)
				if time.Until(time.UnixMilli(token.ExpiresAt)) <= 4*time.Minute && ctx.Err() == nil {
					fresh, err := c.access()
					fmt.Fprintf(os.Stderr, "Claude %d renewal extended=%t\n", i+1, err == nil && fresh.ExpiresAt > token.ExpiresAt)
				}
			}
			if !c.matches(ctx, p.IDs[i]) {
				return
			}
			token, e = c.access()
			if e != nil {
				return
			}
			expiry[i] = time.UnixMilli(token.ExpiresAt)
			verified[i] = true
			if skip[i] {
				return
			}
			if !expiry[i].After(time.Now()) {
				failures[i] = ErrAccount
				return
			}
			failures[i] = metadata(ctx, "/api/oauth/usage", map[string]string{"Authorization": "Bearer " + token.AccessToken, "anthropic-beta": "oauth-2025-04-20"}, &next[i])
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	for i, id := range p.IDs {
		if busy[i] {
			continue
		}
		if !skip[i] || !verified[i] {
			u.update(id, time.Now(), next[i], verified[i], failures[i])
		}
		check := u.checks[id]
		check.expiry = expiry[i]
		u.checks[id] = check
	}
}
