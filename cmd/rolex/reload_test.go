package main

import (
	"os"
	"path/filepath"
	"rolex/internal/continuity"
	"rolex/internal/telegram"
	"strings"
	"testing"
)

func TestHotProfile(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".rolex")
	h := filepath.Join(home, ".hermes")
	dir := filepath.Join(root, "skills", "devops", "updated")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s := telegram.Scope{Chat: 42, Sender: 42, Kind: "dm", Profile: "main", Bot: "test", Access: "owner", Workspace: "owner"}
	set := func(path, value string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(root, path), []byte(value), 0600); e != nil {
			t.Fatal(e)
		}
	}
	set("persona.md", "first")
	refresh := refreshProfile(h, s, nil, liveProfile(h, s, nil, "first"), &continuity.Library{})
	a, _ := refresh().Prompt(s)
	if !strings.Contains(a, "30초 이상") || !strings.Contains(a, "deploy/background.py") {
		t.Fatal("independent long commands must be handed off at launch")
	}
	set("operations.md", "new recovery rules")
	set("persona.md", "second")
	set("skills/devops/updated/SKILL.md", "use MEDIA:/image.png and browser_exec")
	p := refresh()
	b, _ := p.Prompt(s)
	if a == b || !strings.Contains(b, "new recovery rules") || !strings.Contains(b, "second") {
		t.Fatal("profile stale")
	}
	x, _, err := p.SkillContext(s, "devops/updated\nrun")
	if err != nil || !strings.Contains(x.Body, "발신 전용") || !strings.Contains(x.Body, "Playwright") {
		t.Fatal("skill stale", err)
	}
	set("persona.md", "")
	c, _ := refresh().Prompt(s)
	if b != c {
		t.Fatal("invalid settings replaced last valid")
	}
}
