package continuity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sampleBook(t *testing.T) (*Notebook, func(string, string)) {
	t.Helper()
	dir := t.TempDir()
	write := func(path, text string) {
		path = filepath.Join(dir, path)
		if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(path, []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	return &Notebook{Vault: filepath.Join(dir, "vault"), Hermes: filepath.Join(dir, "hermes"), OwnerName: "테스터"}, write
}
func TestProfileFields(t *testing.T) {
	n, w := sampleBook(t)
	w("vault/p.md", "- 이름: 테스터\n- 출생: 2002년 12월 20일\n- 학년: 3학년 (2026년 3월 기준)\n- 학교: 학교A\n- 연락처: private")
	w("vault/q.md", "- 이름: 타인\n- 출생: 1994년 4월 1일\n- 학년: 2학년 (2026년 3월 기준)")
	now := time.Date(2026, 12, 19, 18, 0, 0, 0, time.UTC)
	hit, ok := n.profile(n.catalog(), "내 나이와 학년", now)
	if !ok || !strings.Contains(hit.Text, "만 23세") || !strings.Contains(hit.Text, "3학년 (2026년 3월 기준)") || strings.Contains(hit.Text, "2002") || strings.Contains(hit.Text, "학교A") {
		t.Fatal(hit)
	}
	if got := n.Find("내 학년"); len(got) != 1 || strings.Contains(got[0].Text, "나이") {
		t.Fatal("unrequested age", got)
	}
	if got := n.FindPeer("테스터 학년"); len(got) != 1 || !strings.Contains(got[0].Text, "3학년") {
		t.Fatal("named owner", got)
	}
	if got := n.FindPeer("내 학년"); len(got) != 0 {
		t.Fatal("caller is not owner", got)
	}
	if n.Find("오늘 날씨") != nil {
		t.Fatal("generic query")
	}
	w("vault/past.md", "- 이름: 테스터\n- 학년: 2학년 (2025년 3월 기준)")
	n.checked = time.Time{}
	if h, ok := n.profile(n.catalog(), "내 학년", now); !ok || !strings.Contains(h.Text, "3학년") {
		t.Fatal(h)
	}
	w("vault/r.md", "- 이름: 테스터\n- 학년: 2학년 (2026년 3월 기준)")
	n.checked = time.Time{}
	if h := n.Find("내 학년"); len(h) != 1 || !strings.Contains(h[0].Text, "불일치") {
		t.Fatal(h)
	}
}
func TestNotebookLinksAndBoundaries(t *testing.T) {
	n, w := sampleBook(t)
	w("vault/Orchid.md", "[[docs/Index#infra|alias]]")
	w("vault/docs/Index.md", "[[Orchid]]\n[[nodes]]")
	w("vault/docs/nodes.md", "neon deployment uses four cards\npassword: neon secret\n```\nneon Orchid code only\n```")
	w("vault/bystander.md", "neon deployment elsewhere")
	w("vault/.trash/Orchid.md", "neon private")
	w("vault/보관/Orchid.md", "neon private")
	w("other.md", "neon private")
	if e := os.Symlink(filepath.Join(filepath.Dir(n.Vault), "other.md"), filepath.Join(n.Vault, "Orchid-neon.md")); e != nil {
		t.Fatal(e)
	}
	if got := n.FindPeer("Orchid neon"); len(got) != 1 || got[0].Text != "neon deployment uses four cards" {
		t.Fatal("named project", got)
	}
	h := n.Find("옵시디언 Orchid neon")
	if len(h) != 1 || h[0].Text != "neon deployment uses four cards" {
		t.Fatal(h)
	}
	w("vault/docs/nodes.md", "neon changed")
	if h := n.Find("옵시디언 Orchid neon"); len(h) != 0 {
		t.Fatal("stale quote", h)
	}
	n.checked = time.Time{}
	if h := n.Find("옵시디언 Orchid neon"); len(h) != 1 || h[0].Text != "neon changed" {
		t.Fatal(h)
	}
}
func TestNotebookFederation(t *testing.T) {
	n, w := sampleBook(t)
	w("vault/Orchid.md", "[[스킬/ops/neon]]\n[[메모리/USER]]")
	w("hermes/skills/ops/neon/SKILL.md", "description: inventory reconciliation\n```\nprivate command\n```")
	w("hermes/memories/USER.md", "inventory preference is short tables")
	w("hermes/memories/private.md", "inventory private")
	h := n.Find("옵시디언 Orchid inventory")
	if len(h) != 2 || h[0].Kind == h[1].Kind || strings.Contains(h[0].Text+h[1].Text, "private") {
		t.Fatal(h)
	}
}

func TestExtendedNotebookReadsMultipleLines(t *testing.T) {
	n, write := sampleBook(t)
	var lines []string
	for i := 0; i < 14; i++ {
		lines = append(lines, "Orchid "+strings.Repeat(string(rune('a'+i))+" ", 90))
	}
	write("vault/Orchid.md", strings.Join(lines, "\n"))
	h := n.Find("옵시디언 Orchid 자료 전체 분석")
	if len(h) == 0 || len(h[0].Text) < 2000 || !strings.Contains(h[0].Text, strings.TrimSpace(lines[13])) {
		t.Fatal("missing long evidence")
	}
}
