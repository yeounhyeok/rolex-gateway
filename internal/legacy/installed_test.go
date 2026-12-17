package legacy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"rolex/internal/telegram"
	"testing"
)

func TestInstalledTopic(t *testing.T) {
	if os.Getenv("ROLEX_LIBRARY_TEST") != "yes" {
		t.SkipNow()
	}
	h, _ := os.UserHomeDir()
	var cfg struct{ Owner, Group, Research, BotID int64 }
	b, e := os.ReadFile(filepath.Join(h, ".rolex/telegram.json"))
	if e != nil || json.Unmarshal(b, &cfg) != nil {
		t.Fatal("config")
	}
	owner := telegram.Scope{Bot: "hermes_rolex_bot", Kind: "dm", Profile: "main", Chat: cfg.Owner, Sender: cfg.Owner, Workspace: "owner", Access: "owner-dm"}
	s := telegram.Scope{Bot: owner.Bot, Kind: "topic", Profile: "main", Chat: cfg.Group, Sender: cfg.Owner, Thread: 8, Workspace: "forum", Access: "forum-owner"}
	users := map[int64]bool{cfg.Owner: true}
	p := telegram.Policy{Bot: owner.Bot, BotID: cfg.BotID, Chats: map[int64]telegram.Rule{cfg.Owner: {Private: true, Users: users, Profile: owner.Profile, Workspace: owner.Workspace, Access: owner.Access}, cfg.Group: {Users: users, Profile: s.Profile, Workspace: s.Workspace, Access: s.Access}}}
	r := Reader{Home: filepath.Join(h, ".hermes"), Owner: owner, Manifest: filepath.Join(h, ".rolex/history.json"), Groups: map[telegram.Scope]bool{s: true}, Policy: func() telegram.Policy { return p }}
	hits, e := r.PriorAnswers(context.Background(), s, []string{"ino", "qwen"})
	t.Log("verified matching lines", len(hits), e)
	if len(hits) == 0 || e != nil {
		t.Fail()
	}

	s.Chat = cfg.Research
	s.Profile, s.Workspace, s.Access = "research-library-617", "research", "research-owner"
	p.Chats[s.Chat] = telegram.Rule{Users: users, Profile: s.Profile, Workspace: s.Workspace, Access: s.Access}
	for _, thread := range []int64{326, 456, 470} {
		s.Thread = thread
		r.Groups[s] = true
		hits, e = r.PriorAnswers(context.Background(), s, []string{"e-Advisor", "연구", "모델", "프로젝트"})
		t.Log("research topic", thread, "matches", len(hits), e)
		if e != nil || len(hits) == 0 {
			t.Fail()
		}
	}
}
