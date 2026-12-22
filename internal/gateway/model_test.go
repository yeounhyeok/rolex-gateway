package gateway

import (
	"path/filepath"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"testing"
)

func TestAnswerModelLabel(t *testing.T) {
	for _, c := range [][4]string{
		{"claude", "claude-opus-5-5", "sonnet", "Claude Opus 5.5"},
		{"claude", "claude-haiku-4-5-20251001", "haiku", "Claude Haiku 4.5-20251001"},
		{"codex", "gpt-5.5", "gpt-other", "Codex · GPT-5.5"},
		{"codex", "gpt-6.3-astra", "gpt-6.2-sol", "Codex · GPT-6.3-Astra"},
		{"codex", "", "gpt-6.3-astra", "설정 모델 · Codex · GPT-6.3-Astra"},
		{"claude", "claude-opus-5-6", "opus", "Claude Opus 5.6"},
		{"claude", "<synthetic>", "sonnet", "설정 모델 · Claude Sonnet"},
		{"claude", "claude-haiku-5-5\nextra", "opus", "설정 모델 · Claude Opus"},
		{"codex", "bad", "bad", ""},
	} {
		if got := (modelCatalog{}).answerModelLabel(c[0], c[1], c[2]); got != c[3] {
			t.Fatalf("model %q got %q", c[1], got)
		}
	}
}

func TestModelCommand(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "state"))
	var saved string
	p := policy()
	p.Chats[42] = telegram.Rule{Private: true, Profile: "owner", Workspace: "home", Access: "owner-v1", Users: map[int64]bool{42: true}, Admins: map[int64]bool{42: true}}
	g := New(db, func() telegram.Policy { return p }, func(store.Turn) (session.Stream, error) { return stub{}, nil })
	defer g.Close()
	g.SetModelHook("sonnet", func(m string) { saved = m })
	if g.Model() != "sonnet" {
		t.Fatal("initial model")
	}
	input(t, g, privateUpdate(1, "/model opus"))
	if g.Model() != "opus" || saved != "opus" {
		t.Fatalf("model=%q saved=%q", g.Model(), saved)
	}
	input(t, g, privateUpdate(2, "/model rm -rf"))
	input(t, g, privateUpdate(3, "/model"))
	if g.Model() != "opus" {
		t.Fatal("invalid name changed the model")
	}
	if d, err := db.TakeDelivery(); err != nil || !strings.Contains(d.Body, "opus") {
		t.Fatalf("no /model reply queued: %v %q", err, d.Body)
	}
	if ValidModel("opus; id") || !ValidModel("claude-sonnet-4-5") {
		t.Fatal("model name validation")
	}
}
