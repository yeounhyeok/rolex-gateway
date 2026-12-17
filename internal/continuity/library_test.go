package continuity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIndexScopeAndSanitizing(t *testing.T) {
	h := t.TempDir()
	write := func(p, b string) {
		p = filepath.Join(h, p)
		if os.MkdirAll(filepath.Dir(p), 0700) != nil || os.WriteFile(p, []byte(b), 0600) != nil {
			t.Fatal("fixture")
		}
	}
	write("repo/docs/orchid.md", "# orchid.edge.example on elm7\nBrowser → elm7:8000\nSECRET=orchid.edge.example\norchid.edge.example 192.168.0.1")
	write("repo/compose/elm7/plum/docker-compose.yml", "plum SECRETSTRING")
	write("hermes/skills/devops/elm7/SKILL.md", "description: deployment of elm7\n# elm7\n")
	write("hermes/memories/USER.md", "orchid.edge.example PRIVATE")
	write("vault/not-allowed.md", "orchid.edge.example PRIVATE")
	write("not-allowed", "orchid.edge.example PRIVATE")
	if e := os.Symlink(filepath.Join(h, "not-allowed"), filepath.Join(h, "repo/docs/leak.md")); e != nil {
		t.Fatal(e)
	}
	l := Library{Repo: h + "/repo", Vault: h + "/vault", Hermes: h + "/hermes"}
	c := l.Lookup("orchid.edge.example를 elm7에서 옮길까?")
	s := ""
	for _, v := range c.Hits {
		s += v.Name + v.Text
	}
	if !c.Local || !strings.Contains(s, "elm7:8000") || !strings.Contains(s, "devops/elm7") || strings.Contains(s, "PRIVATE") || strings.Contains(s, "SECRET") || strings.Contains(s, "192.168") {
		t.Fatal("unexpected index result", s)
	}
	if !l.Lookup("plum 어디 있어").Local || l.Lookup("elm78").Local {
		t.Fatal("host boundaries")
	}
}
