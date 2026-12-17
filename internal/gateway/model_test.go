package gateway

import (
	"path/filepath"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"testing"
)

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
