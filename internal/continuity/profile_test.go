package continuity

import (
	"os"
	"path/filepath"
	"rolex/internal/telegram"
	"strings"
	"testing"
)

func TestBadPathsAndSections(t *testing.T) {
	h := t.TempDir()
	s := telegram.Scope{Bot: "bot", Chat: 1, Sender: 1, Profile: "owner", Access: "a", Workspace: "w", Kind: "dm"}
	p := Profile{Owner: s, Home: h, Skills: map[string]bool{"ops/demo": true, "../notes": true}}
	dir := filepath.Join(h, "skills/ops/demo")
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(dir, "SKILL.md")
	if e := os.WriteFile(filepath.Join(h, "secret"), []byte("not a skill"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink("../../../secret", path); e != nil {
		t.Fatal(e)
	}
	for _, arg := range []string{"ops/demo\ntask", "../notes\ntask", "ops/demo::A\ntask"} {
		if _, _, e := p.Skill(s, arg); e == nil {
			t.Fatal("unsafe path")
		}
	}
	if e := os.Remove(path); e != nil {
		t.Fatal(e)
	}
	for _, x := range []string{"## A\n" + strings.Repeat("가", 3001), "## A\none\n## A\ntwo", "~~~\n## A\nfoo\n~~~", "## A\n~~~\nabc"} {
		if e := os.WriteFile(path, []byte(x), 0600); e != nil {
			t.Fatal(e)
		}
		if _, _, e := p.Skill(s, "ops/demo::A\ncheck"); e == nil {
			t.Fatal("invalid heading accepted")
		}
	}
}
