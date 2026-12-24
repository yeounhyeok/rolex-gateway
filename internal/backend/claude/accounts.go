package claude

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"rolex/internal/backend"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const First = "Claude-1-new"
const Second = "Claude-2-new"

var ErrAccount = backend.ErrAccount

type Identity struct{ Name, Fingerprint string }
type Pair struct {
	profiles [2]Config
	IDs      [2]Identity
}

func (c Config) env() []string {
	home, path := c.Home, "/usr/local/bin:/usr/bin:/bin"
	if c.ownerHome != "" {
		home = c.ownerHome
		path = filepath.Join(home, ".local/bin") + ":" + path + ":/usr/local/sbin:/usr/sbin:/sbin"
	}
	// Claude Code 2.1.296 reserves 20,000 tokens before applying the percentage.
	// The effectiveWindow in its compact diagnostics must equal ContextCap.
	env := []string{"HOME=" + home, "CLAUDE_CONFIG_DIR=" + filepath.Join(c.Home, ".claude"), "PATH=" + path, "LANG=C.UTF-8", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1",
		"CLAUDE_CODE_AUTO_COMPACT_WINDOW=" + strconv.Itoa(backend.ContextCap+20000),
		"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE=" + strconv.Itoa(backend.CompactPercent)}
	if c.ownerHome != "" {
		env = append(env, "BASH_MAX_OUTPUT_LENGTH=4000")
		runtime := "/run/user/" + strconv.Itoa(os.Geteuid())
		if os.Getenv("XDG_RUNTIME_DIR") == runtime {
			env = append(env, "XDG_RUNTIME_DIR="+runtime)
		}
	}
	return env
}
func privateDir(dir string, create bool) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return ErrAccount
	}
	if create {
		if e := os.Mkdir(dir, 0700); e != nil && !os.IsExist(e) {
			return ErrAccount
		}
	}
	info, e := os.Lstat(dir)
	if e != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return ErrAccount
	}
	return nil
}

// root is a trusted local application directory, never a Telegram parameter.
func Native(root, bin, name string, create bool) (Config, error) {
	if (name != First && name != Second) || !filepath.IsAbs(bin) || privateDir(root, create) != nil {
		return Config{}, ErrAccount
	}
	real, e := filepath.EvalSymlinks(root)
	if e != nil || real != root {
		return Config{}, ErrAccount
	}
	base := filepath.Join(root, "accounts")
	home := filepath.Join(base, name)
	work := filepath.Join(home, "work")
	for _, d := range []string{base, home, filepath.Join(home, ".claude"), work} {
		if privateDir(d, create) != nil {
			return Config{}, ErrAccount
		}
	}
	return Config{Home: home, Dir: work, Binary: bin}, nil
}

// Intended for the owner's own TTY. Never proxy a sign-in through chat.
func Login(root, bin, name string) error {
	if info, e := os.Stdin.Stat(); e != nil || info.Mode()&os.ModeCharDevice == 0 {
		return ErrAccount
	}
	cfg, e := Native(root, bin, name, true)
	if e != nil {
		return e
	}
	lock, e := os.OpenFile(filepath.Join(root, "gateway.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if e != nil {
		return ErrAccount
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return ErrAccount
	}
	cmd := exec.Command(bin, "auth", "login", "--claudeai")
	cmd.Env = cfg.env()
	cmd.Dir = cfg.Dir
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

type status struct {
	LoggedIn                                               bool
	AuthMethod, APIProvider, OrgID, Email, ConfigDirectory string
}

func (s status) identity(home string) (string, error) {
	mail := strings.ToLower(strings.TrimSpace(s.Email))
	org := strings.ToLower(strings.TrimSpace(s.OrgID))
	if !s.LoggedIn || s.AuthMethod != "claude.ai" || s.APIProvider != "firstParty" || mail == "" || org == "" || s.ConfigDirectory != filepath.Join(home, ".claude") {
		return "", ErrAccount
	}
	h := sha256.Sum256([]byte(mail + "\x00" + org))
	return hex.EncodeToString(h[:]), nil
}
func (c Config) probe(ctx context.Context) (status, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Binary, "auth", "status", "--json")
	cmd.Env = c.env()
	cmd.Dir = c.Dir
	cmd.WaitDelay = time.Second
	b, e := cmd.Output()
	var s status
	if e != nil || json.Unmarshal(b, &s) != nil {
		return status{}, ErrAccount
	}
	return s, nil
}
func PairStatus(ctx context.Context, root, bin string) (Pair, [2]bool, error) {
	var pair Pair
	var ok [2]bool
	var orgs [2]string
	for i, name := range []string{First, Second} {
		c, e := Native(root, bin, name, false)
		if e != nil {
			continue
		}
		s, e := c.probe(ctx)
		if e != nil {
			continue
		}
		fp, e := s.identity(c.Home)
		if e != nil {
			continue
		}
		ok[i] = true
		orgs[i] = strings.ToLower(strings.TrimSpace(s.OrgID))
		pair.profiles[i] = c
		pair.IDs[i] = Identity{name, fp}
	}
	if !ok[0] || !ok[1] || orgs[0] == orgs[1] || pair.IDs[0].Fingerprint == pair.IDs[1].Fingerprint {
		return Pair{}, ok, ErrAccount
	}
	return pair, ok, nil
}
func (p Pair) Valid() bool {
	return p.IDs[0].Name == First && p.IDs[1].Name == Second && p.IDs[0].Fingerprint != "" && p.IDs[1].Fingerprint != "" && p.IDs[0].Fingerprint != p.IDs[1].Fingerprint && p.profiles[0].Home != "" && p.profiles[1].Home != "" && p.profiles[0].Home != p.profiles[1].Home
}
func (p Pair) Open(ctx context.Context, id Identity, model, prompt, native string, resume bool) (*Client, error) {
	return p.OpenScoped(ctx, id, model, prompt, native, resume, false)
}
func (p Pair) OpenScoped(ctx context.Context, id Identity, model, prompt, native string, resume, ownerTools bool) (*Client, error) {
	return p.open(ctx, id, model, prompt, native, resume, ownerTools, false, false, "")
}

// OpenAgent is for the exact owner scope only (checked by the caller before the policy snapshot).
func (p Pair) OpenAgent(ctx context.Context, id Identity, model, prompt, native string, resume, forum bool) (*Client, error) {
	return p.open(ctx, id, model, prompt, native, resume, false, true, forum, "")
}

// OpenOwner uses the service user's home while keeping the pinned login and native session directory.
func (p Pair) OpenOwner(ctx context.Context, id Identity, model, prompt, native string, resume bool) (*Client, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) || home == "/" || os.Geteuid() == 0 {
		return nil, ErrAccount
	}
	return p.open(ctx, id, model, prompt, native, resume, false, true, false, home)
}
func (p Pair) open(ctx context.Context, id Identity, model, prompt, native string, resume, ownerTools, agent, forum bool, ownerHome string) (*Client, error) {
	for i, entry := range p.IDs {
		if id == entry && id.Fingerprint != "" {
			c := p.profiles[i]
			root := filepath.Dir(filepath.Dir(c.Home))
			if cfg, e := Native(root, c.Binary, entry.Name, false); e != nil || cfg != c {
				return nil, ErrAccount
			}
			s, e := c.probe(ctx)
			if e != nil {
				return nil, ErrAccount
			}
			fp, e := s.identity(c.Home)
			if e != nil || fp != id.Fingerprint {
				return nil, ErrAccount
			}
			c.Forum = forum
			c.ownerHome = ownerHome
			c.LocalOnly = LocalOnly(ctx)
			c.Prompt = prompt
			c.Model = model
			c.Effort, _ = ctx.Value(effortKey{}).(string)
			if ownerTools {
				// Operator-staged, read-only input, separate from account and session state.
				c.Dir = filepath.Join(root, "test-input")
				if privateDir(c.Dir, false) != nil {
					return nil, ErrAccount
				}
			}
			return c.start(native, resume, ownerTools, agent)
		}
	}
	return nil, ErrAccount
}

// Enroll only after verifying both accounts. On later restarts a down account
// must not take Telegram, the shared queue, and the other account offline.
// Every native open still probes the precise original identity.
func EnrolledPair(ctx context.Context, root, bin string) (Pair, error) {
	path := filepath.Join(root, "account-identities")
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		p, _, e := PairStatus(ctx, root, bin)
		if e != nil {
			return Pair{}, e
		}
		b, _ = json.Marshal(p.IDs)
		f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return Pair{}, e
		}
		defer f.Close()
		if _, e = f.Write(b); e != nil {
			return Pair{}, e
		}
		return p, f.Sync()
	}
	var p Pair
	if err != nil || json.Unmarshal(b, &p.IDs) != nil {
		return Pair{}, ErrAccount
	}
	for i, name := range []string{First, Second} {
		cfg, e := Native(root, bin, name, false)
		if e != nil {
			return Pair{}, e
		}
		p.profiles[i] = cfg
	}
	if !p.Valid() {
		return Pair{}, ErrAccount
	}
	return p, nil
}

type effortKey struct{}

func WithEffort(ctx context.Context, level string) context.Context {
	return context.WithValue(ctx, effortKey{}, level)
}
