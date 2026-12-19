package gateway

import (
	"context"
	"os"
	"path/filepath"
	"rolex/internal/continuity"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"testing"
)

func privateUpdate(i int64, text string) telegram.Update {
	return telegram.Update{ID: i, Message: &telegram.Message{ID: 100 + i, From: telegram.User{ID: 42}, Chat: telegram.Chat{ID: 42, Type: "private"}, Text: text}}
}
func TestContinuityIsolationAndReload(t *testing.T) {
	h := t.TempDir()
	dir := filepath.Join(h, "state")
	file := func(path, body string) {
		p := filepath.Join(h, path)
		must(t, os.MkdirAll(filepath.Dir(p), 0700))
		must(t, os.WriteFile(p, []byte(body), 0600))
	}
	file("memories/USER.md", "personal marker\n§\nother-hidden")
	file("memories/MEMORY.md", "unrelated")
	path := "skills/ops/demo/SKILL.md"
	file(path, "---\nname: NotInPrompt\n---\n## Pick\nfirst-body\n## Skip\nother-hidden")
	p := policy()
	p.Chats[42] = telegram.Rule{Private: true, Profile: "owner", Workspace: "home", Access: "owner-v1", Users: map[int64]bool{42: true}, Admins: map[int64]bool{42: true}}
	owner, e := p.Admit(privateUpdate(1, "test"))
	must(t, e)
	group, e := p.Admit(update(2, "test"))
	must(t, e)
	prof := continuity.Profile{Owner: owner.Scope, Home: h, Persona: "owner-only", Groups: map[telegram.Scope]string{group.Scope: "public"}, Skills: map[string]bool{"ops/demo": true}}
	if x, ok := prof.Prompt(group.Scope); !ok || x != "public" {
		t.Fatal("group prompt")
	}
	wrong := owner.Scope
	wrong.Access = "other"
	if _, ok := prof.Prompt(wrong); ok {
		t.Fatal("cross access")
	}
	db := fresh(t, dir)
	var opened []store.Turn
	start := func() *Engine {
		g := New(db, func() telegram.Policy { return p }, func(v store.Turn) (session.Stream, error) { opened = append(opened, v); return stub{}, nil })
		g.attach(prof)
		return g
	}
	g := start()
	defer func() { g.Close() }()
	turn := func(u telegram.Update) string {
		input(t, g, u)
		must(t, g.Work(context.Background()))
		d := deliver(t, g, u.ID+700)
		if strings.Contains(d.Body, "other-hidden") || strings.Contains(d.Body, "NotInPrompt") {
			t.Fatal("unselected context")
		}
		return d.Body
	}
	if !strings.Contains(turn(privateUpdate(1, "marker")), "personal marker") {
		t.Fatal("memory absent")
	}
	if strings.Contains(turn(update(2, "marker")), "personal") || strings.Contains(turn(privateUpdate(3, "marker")), "personal") {
		t.Fatal("leak or repeat")
	}
	req := "/skill ops/demo::Pick\nwork"
	if _, err := g.Ingest(update(4, req)); err != telegram.Denied {
		t.Fatal("group skill")
	}
	if !strings.Contains(turn(privateUpdate(5, req)), "first-body") {
		t.Fatal("selection")
	}
	g.Close()
	db.Close()
	db = fresh(t, dir)
	g = start()
	if s := turn(privateUpdate(6, req)); !strings.Contains(s, "reuse") || strings.Contains(s, "first-body") || !opened[len(opened)-1].Resume {
		t.Fatal("resume dedup")
	}
	file(path, "## Pick\nupdated-body")
	if !strings.Contains(turn(privateUpdate(7, req)), "updated-body") {
		t.Fatal("stale content")
	}
	if !strings.Contains(turn(privateUpdate(8, "/skill ops/missing\nfoo")), "불러오지") {
		t.Fatal("unapproved")
	}
	if !strings.Contains(turn(privateUpdate(9, req)), "reuse") {
		t.Fatal("lost binding")
	}
	turn(privateUpdate(10, "/new"))
	if !strings.Contains(turn(privateUpdate(11, req)), "updated-body") {
		t.Fatal("new session missing skill")
	}
}

func TestScopedOpsSkill(t *testing.T) {
	h := t.TempDir()
	p := policy()
	in, err := p.Admit(update(1, "롤렉스 컨텍스트 설정 고쳐줘"))
	must(t, err)
	prof := continuity.Profile{SkillHome: h, Groups: map[telegram.Scope]string{in.Scope: "forum"}, Skills: map[string]bool{opsSkill: true}}
	path := filepath.Join(h, "skills", opsSkill, "SKILL.md")
	must(t, os.MkdirAll(filepath.Dir(path), 0700))
	must(t, os.WriteFile(path, []byte("approved procedure"), 0600))
	g := New(fresh(t, filepath.Join(h, "db")), policy, nil)
	defer g.Close()
	g.yolo, g.routing = true, true
	g.attach(prof)
	verify := func(q string, follow, want bool) {
		t.Helper()
		var v store.Turn
		v.Text, v.Followup, v.Scope = q, follow, in.Scope
		must(t, g.prepare(&v))
		if (v.Skill == opsSkill) != want || strings.Contains(v.Text, "approved procedure") != want || !strings.HasSuffix(v.Text, q) {
			t.Errorf("unexpected ops skill for %q: %q", q, v.Text)
		}
	}
	verify("롤렉스 컨텍스트 설정 고쳐줘", false, true)
	verify("ROLEX에 Gemini 모델 추가", false, true)
	verify("@hermes_rolex_bot 앱 재시작", false, false)
	verify("롤렉스 지금 몇 시야", false, false)
	verify("[ROLEX 백그라운드 #88 종료 코드 0]\n인계 내용 · 앱 배포", true, false)
	verify("[ROLEX 백그라운드 #89 종료 코드 0]\n인계 내용 · ROLEX 배포 검증", true, true)
	delete(prof.Skills, opsSkill)
	verify("ROLEX 배포", false, false)
}
