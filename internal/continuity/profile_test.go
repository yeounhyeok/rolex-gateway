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

func TestProgressiveSkill(t *testing.T) {
	root := t.TempDir()
	owner := telegram.Scope{Bot: "bot", Chat: 1, Sender: 1, Profile: "main", Workspace: "home", Access: "owner", Kind: "dm"}
	p := Profile{Owner: owner, SkillHome: root, Skills: map[string]bool{"ops/demo": true}}
	dir := filepath.Join(root, "skills/ops/demo")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	body := "## Prerequisites\nKeep the backup.\n## Background\n" + strings.Repeat("long context ", 500) + "\n## Restart\nUse the correct service."
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	item, _, err := p.SkillContext(owner, "ops/demo\nrestart")
	if err != nil || len(item.Body) > 2000 || !strings.Contains(item.Body, "Keep the backup.") || !strings.Contains(item.Body, "correct service") || strings.Contains(item.Body, "long context") {
		t.Fatal("missing important sections or oversized")
	}
	full, _, err := p.SkillContext(owner, "ops/demo::*\nrestart")
	if err != nil || full.Body != body {
		t.Fatal("full read")
	}
	section, _, err := p.SkillContext(owner, "ops/demo::Background\nrestart")
	if err != nil || !strings.Contains(section.Body, "long context") || strings.Contains(section.Body, "correct service") {
		t.Fatal("exact section")
	}
}
