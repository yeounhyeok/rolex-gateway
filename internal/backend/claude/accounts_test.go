package claude

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCompactionPercentage(t *testing.T) {
	for _, cfg := range []Config{{}, {ownerHome: t.TempDir()}, {apiKeyFile: "fixture"}} {
		if !slices.Contains(cfg.env(), "CLAUDE_CODE_AUTO_COMPACT_WINDOW=278048") || !slices.Contains(cfg.env(), "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE=80") {
			t.Fatal("compaction policy missing")
		}
	}
}

func TestOwnerOutputLimit(t *testing.T) {
	cfg := Config{Home: t.TempDir(), ownerHome: t.TempDir()}
	if !slices.Contains(cfg.env(), "BASH_MAX_OUTPUT_LENGTH=6000") {
		t.Fatal("owner shell output limit missing")
	}
}

func TestSeparateNativeHomes(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "state")
	bin := filepath.Join(dir, "fixture")
	ctx := context.Background()
	if e := os.WriteFile(bin, []byte(`#!/bin/sh
set -eu
test "$1 $2 $3" = 'auth status --json'
test "$CLAUDE_CONFIG_DIR" = "$HOME/.claude"
test "$PWD" = "$HOME/work"
test -z "${ANTHROPIC_API_KEY:-}${CLAUDE_CODE_OAUTH_TOKEN:-}"
org=${HOME##*/}
if test -f "$HOME/duplicate";then org=Claude-1-new;fi
printf '{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","orgId":"%s","email":"%s@example.invalid","configDirectory":"%s"}\n' "$org" "${HOME##*/}" "$CLAUDE_CONFIG_DIR"
`), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("ANTHROPIC_API_KEY", "fake")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "fake")
	if _, e := Native(root, bin, "../unknown", true); e == nil {
		t.Fatal("bad name accepted")
	}
	a, e := Native(root, bin, First, true)
	if e != nil {
		t.Fatal(e)
	}
	if _, ok, e := PairStatus(ctx, root, bin); e == nil || !ok[0] || ok[1] {
		t.Fatal("missing slot accepted")
	}
	b, e := Native(root, bin, Second, true)
	if e != nil || a.Home == b.Home {
		t.Fatal("same home")
	}
	if p, _, e := PairStatus(ctx, root, bin); e != nil || !p.Valid() {
		t.Fatal("valid pair rejected")
	}
	if e = os.WriteFile(filepath.Join(b.Home, "duplicate"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	if _, _, e = PairStatus(ctx, root, bin); e == nil {
		t.Fatal("same organization accepted")
	}
	if e = os.Chmod(a.Home, 0755); e != nil {
		t.Fatal(e)
	}
	if _, e = Native(root, bin, First, false); e == nil {
		t.Fatal("unsafe directory")
	}
}
