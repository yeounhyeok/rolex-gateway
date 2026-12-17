package continuity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInstalledKnowledge(t *testing.T) {
	if os.Getenv("ROLEX_LIBRARY_TEST") != "yes" {
		t.SkipNow()
	}
	h, _ := os.UserHomeDir()
	l := &Library{Hermes: filepath.Join(h, ".hermes"), Repo: filepath.Join(h, "work/Yeoun-Homelab-IaC"), Vault: filepath.Join(h, "docker_volumes/syncthing_arm/data/Obsidian")}
	for _, tc := range []struct {
		q       string
		matches []string
	}{
		{"chat.yeoun.org 를 ino 에서 호스팅하는거 어때", []string{"ino-workstation-shared-gpu-ops", "open-webui-backend-and-upgrade-ops", "n4200", "4060", "Qwen4", "Open WebUI", "n4000"}},
		{"ino에서 뭐 돌려?", []string{"4060", "Qwen4"}},
		{"n4000에 뭐가 있어?", []string{"compose/n4000"}},
		{"vikunja 어디 있어?", []string{"compose/n4200"}},
		{"오늘 날씨 어때", nil}, {"안녕", nil}, {"Reply OK only.", nil}} {
		t0 := time.Now()
		c := l.Lookup(tc.q)
		t.Log("local", c.Local, "sources", len(c.Hits), time.Since(t0))
		if c.Local != (tc.matches != nil) {
			t.Error("routing", tc.q)
		}
		body := ""
		for _, hit := range c.Hits {
			body += hit.Name + hit.Text
		}
		for _, key := range tc.matches {
			if !strings.Contains(body, key) {
				t.Error("missing", key)
			}
		}
	}
	t.Log("style", len(Style(l.Hermes)), "docs", len(l.load()))
}
