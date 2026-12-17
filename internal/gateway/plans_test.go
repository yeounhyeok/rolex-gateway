package gateway

import (
	"path/filepath"
	"rolex/internal/continuity"
	"rolex/internal/store"
	"strings"
	"testing"
)

func TestEvidenceCoverageAndBypass(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "db"))
	g := New(db, policy, nil)
	defer g.Close()
	g.yolo, g.routing = true, true
	hits := []continuity.Hit{
		{Kind: "Obsidian", Name: "primary.md", Text: "essential evidence"},
		{Kind: "Obsidian", Name: "secondary.md", Text: "orchid overview\norchid " + strings.Repeat("long ", 55) + "\norchid warning\norchid newtopic"},
		{Kind: "IaC", Name: "deploy.md", Text: "current infra"},
	}
	for _, q := range []string{"orchid newtopic", "orchid 원문", "orchid 상세 조사", "서버 점검", "서버 GPU 디스크 상태", "서버 재시작 후 상태 점검", "윈도 서버 점검", "틀렸어"} {
		v := store.Turn{Text: q, Seq: 1, Model: "sonnet", Backend: "claude"}
		r := continuity.Context{Terms: continuity.Terms(q), Hits: hits}
		g.plan(&v, q, &r)
		if !strings.HasSuffix(v.Text, q) {
			t.Fatal("request lost")
		}
		switch q {
		case "orchid newtopic":
			s := r.Hits[1].Text
			if v.Plan.Kind != "note-lookup" || strings.Contains(s, "long") || !strings.Contains(s, "warning") || !strings.Contains(s, "newtopic") || r.Hits[0] != hits[0] || r.Hits[2] != hits[2] {
				t.Fatal("missing evidence", r.Hits)
			}
			t.Log("secondary chars", len([]rune(hits[1].Text)), "->", len([]rune(s)))
		case "서버 점검", "서버 GPU 디스크 상태":
			if v.Plan.Kind != "linux-status" || !strings.Contains(v.Text, "probe.py HOST") || strings.Contains(q, "GPU") && !strings.Contains(v.Text, "disk,gpu") {
				t.Fatal(v.Text)
			}
		default:
			if v.Plan.Kind != "" || r.Hits[1] != hits[1] {
				t.Fatal("unexpected optimization", q)
			}
		}
	}
}
