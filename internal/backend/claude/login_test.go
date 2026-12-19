package claude

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

const fakeAuth = `#!/bin/sh
set -eu
umask 077
test "$HOME/.claude" = "$CLAUDE_CONFIG_DIR"
case "$1 $2" in
"auth login")
 test "$3" = --claudeai
 test ! -f "$HOME/../cancel"
 test ! -f "$CLAUDE_CONFIG_DIR/.credentials.json"
 echo '{"claudeAiOauth":{"accessToken":"fixture-new","expiresAt":4102444800000}}' > "$CLAUDE_CONFIG_DIR/.credentials.json"
 ;;
"auth status")
 mail=foo
 if test -f "$HOME/../wrong" || test -f "$HOME/rollback";then mail=bar;fi
 printf '{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","orgId":"org","email":"%s@example.invalid","configDirectory":"%s"}\n' "$mail" "$CLAUDE_CONFIG_DIR"
 ;;
"-p --input-format")
 test "$3" = stream-json
 test "$8" = --tools && test "$9" = ""
 echo '{"claudeAiOauth":{"accessToken":"fixture-refreshed","expiresAt":4102444800000}}' > "$CLAUDE_CONFIG_DIR/.credentials.json"
 cat > "$HOME/stdin"
 ;;
*) exit 2;;
esac
`

func authFixture(t *testing.T) (Config, Identity) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake")
	if err := os.WriteFile(bin, []byte(fakeAuth), 0700); err != nil {
		t.Fatal(err)
	}
	c, err := Native(filepath.Join(dir, "rolex"), bin, First, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.credentialPath(), []byte(`{"claudeAiOauth":{"accessToken":"old","expiresAt":10}}`), 0600); err != nil {
		t.Fatal(err)
	}
	st, err := c.probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	fp, err := st.identity(c.Home)
	if err != nil {
		t.Fatal(err)
	}
	return c, Identity{First, fp}
}

func TestStagedRelogin(t *testing.T) {
	for _, mode := range []string{"wrong", "cancel", "rollback", "ok"} {
		t.Run(mode, func(t *testing.T) {
			c, id := authFixture(t)
			if err := os.WriteFile(filepath.Join(c.Home, mode), nil, 0600); err != nil {
				t.Fatal(err)
			}
			err := c.relogin(context.Background(), id)
			if (err == nil) != (mode == "ok") {
				t.Fatal(err)
			}
			want := "old"
			if mode == "ok" {
				want = "fixture-new"
			}
			a, e := c.access()
			files, _ := filepath.Glob(filepath.Join(c.Home, ".sign-in-*"))
			if a.AccessToken != want || e != nil || len(files) > 0 {
				t.Fatal("unexpected installed credential or staging residue")
			}
		})
	}
}

func TestRenewOnlyNearExpiryWithoutUserInput(t *testing.T) {
	c, _ := authFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	old, _ := c.access()
	lock, e := c.lease(syscall.LOCK_EX)
	if e != nil {
		t.Fatal(e)
	}
	c.renewIfDue(ctx, old)
	lock.Close()
	if a, _ := c.access(); a != old {
		t.Fatal("ignored exclusive lease")
	}
	c.renewIfDue(ctx, old)
	newToken, err := c.access()
	input := filepath.Join(c.Home, "stdin")
	b, e := os.ReadFile(input)
	if err != nil || newToken.ExpiresAt <= old.ExpiresAt || e != nil || len(b) != 0 || ctx.Err() != nil {
		t.Fatal("unverified renewal or unexpected prompt")
	}
	if err = os.Remove(input); err != nil {
		t.Fatal(err)
	}
	c.renewIfDue(ctx, newToken)
	if _, err = os.Stat(input); !os.IsNotExist(err) {
		t.Fatal("renewed early")
	}
}

func TestLoginHoldAndExpiry(t *testing.T) {
	var u UsageCache
	ids := [2]Identity{{First, "id1"}, {Second, "id2"}}
	u.Refused(ids[0], false)
	u.update(ids[0], time.Now(), Limits{}, true, nil)
	q := u.Snapshot(ids)
	if !q[0].Unavailable || q[1].Unavailable || u.Quotas(ids)[0].Notice == "" {
		t.Fatal("stale poll erased refusal")
	}
	u.holds[ids[0]] = refusalHold{until: time.Now().Add(-time.Second)}
	if u.Snapshot(ids)[0].Unavailable {
		t.Fatal("stuck hold")
	}
	u.checks[ids[1]] = quotaCheck{expiry: time.Now().Add(-time.Second)}
	if !u.Snapshot(ids)[1].Unavailable {
		t.Fatal("expired account selected")
	}
	u.update(ids[0], time.Now(), Limits{}, true, ErrAuthRefresh)
	if !u.Snapshot(ids)[0].Unavailable {
		t.Fatal("401 treated like quota backoff")
	}
	u.update(ids[0], time.Now(), Limits{}, true, quotaThrottle{})
	if u.Snapshot(ids)[0].Unavailable {
		t.Fatal("429 treated like 401")
	}
}
