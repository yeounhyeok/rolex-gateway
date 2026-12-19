package gateway

import (
	"context"
	"path/filepath"
	"rolex/internal/backend/codex"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"testing"
)

func TestReasoningDefaultsAndIsolation(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "settings"))
	g := New(db, policy, nil)
	defer g.Close()
	g.admit = func(s telegram.Scope) bool { return s.Sender == 42 }
	g.yolo = true
	g.model = "claude-sonnet-5-5"
	g.harness = &harness{guards: map[int64]func(context.Context) bool{-20: func(context.Context) bool { return true }}}
	must(t, g.EnableRouting(codex.Config{Default: "gpt-fixture", Models: []string{"gpt-fixture"}, Efforts: map[string][]string{"gpt-fixture": {"low", "high"}}}))
	input(t, g, update(1, "/reasoning"))
	d := deliver(t, g, 101)
	m, e := g.Picker(d.Scope, d.Command, d.Seq, "home")
	must(t, e)
	if !strings.Contains(m.Text, "5-5 · 추론 high") || !d.Picker {
		t.Fatal(m)
	}
	msg := update(1, "").Message
	msg.ID = 101
	msg.From = telegram.User{ID: 11, Bot: true}
	_, reply, e := g.Click(context.Background(), 2, &telegram.Callback{ID: "q", From: telegram.User{ID: 42}, Message: msg, Data: m.Keys[0][0].Data})
	must(t, e)
	if !strings.Contains(reply.Text, "low") {
		t.Fatal(reply)
	}
	s := d.Scope
	other := s
	other.Thread++
	check := func(s telegram.Scope, model, effort string) {
		t.Helper()
		_, v, w, e := g.selection(s, false)
		if e != nil || v != model || w != effort {
			t.Fatal(v, w, e)
		}
	}
	check(s, g.model, "low")
	check(other, g.model, "high")
	input(t, g, update(3, "/default current"))
	check(other, g.model, "low")
	first := update(4, "queued")
	first.Message.Thread = other.Thread
	input(t, g, first)
	input(t, g, update(5, "/default gpt-fixture"))
	check(other, "gpt-fixture", "high")
	x, e := db.Claim(policy())
	must(t, e)
	if x.Model != g.model || x.Effort != "low" {
		t.Fatal("retroactive change", x.Model, x.Effort)
	}
	must(t, db.Finish(x, "done", nil, true))
	peer := s
	peer.Sender = 43
	check(peer, g.model, "high")
	input(t, g, update(6, "/reasoning max"))
	check(s, "gpt-fixture", "high")
	input(t, g, update(7, "/model opus"))
	check(s, "claude-opus-5-5", "high")
	input(t, g, update(8, "/model default"))
	check(s, "gpt-fixture", "high")
}

func TestLessonsVerifiedScopedAndRevocable(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "lessons"))
	g := New(db, policy, nil)
	defer g.Close()
	var seq int64
	write := func(q, answer string, confirmed bool) store.Turn {
		seq++
		input(t, g, update(seq, q))
		x, e := db.Claim(policy())
		must(t, e)
		x.Learn = true
		x.Tools = true
		x.Question = q
		x.Skill = "devops/gpu"
		must(t, db.Finish(x, answer, nil, confirmed))
		return x
	}
	x := write("ino GPU 드라이버", "원인: 버전 차이\n해결: 모듈 갱신\n검증: 장치 인식 정상", true)
	x.Seq++
	v, e := db.Lessons(x, "GPU")
	must(t, e)
	if len(v) != 1 || v[0].Kind != "절차" {
		t.Fatal(v)
	}
	id := v[0].ID
	x = write("GPU 드라이버 ino", "절차: 모듈 규칙 갱신\n검증: 테스트 통과", true)
	x.Seq++
	v, e = db.Lessons(x, "GPU")
	must(t, e)
	if len(v) != 1 || v[0].ID != id || !strings.Contains(v[0].Body, "규칙") {
		t.Fatal(v)
	}
	peer := x
	peer.Scope.Sender++
	other, e := db.Lessons(peer, "GPU")
	must(t, e)
	if len(other) > 0 {
		t.Fatal("cross-sender")
	}
	if _, e = db.LearnedSkill(peer.Scope, id); e == nil {
		t.Fatal("cross-sender direct")
	}
	write("GPU 드라이버 ino", "절차: 잘못된 절차\n검증: 성공하지 못했습니다", true)
	write("GPU 드라이버 ino", "절차: 응답 불확실\n검증: 통과", false)
	write("추가 작업", "절차: password=test\n검증: 통과", true)
	write("앞으로 반말로 대답해", "ok", true)
	write("앞으로 존댓말로 대답해", "ok", true)
	x = write("python 패키지", "실패: 버전 호환성 문제", true)
	x.Seq++
	x.Skill = ""
	v, e = db.Lessons(x, "GPU python")
	must(t, e)
	if len(v) != 3 {
		t.Fatal(v)
	}
	body, e := db.LearnedSkill(x.Scope, id)
	must(t, e)
	if !strings.Contains(body, "규칙") {
		t.Fatal("unverified revision")
	}
	seq++
	input(t, g, update(seq, "/memory forget 1"))
	if _, e = db.LearnedSkill(x.Scope, id); e == nil {
		t.Fatal("forgotten record available")
	}
}

func TestLiveSearchBoundary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	db := fresh(t, filepath.Join(home, ".rolex"))
	p := policy()
	p.Bot = "hermes_rolex_bot"
	rule := p.Chats[-20]
	rule.Profile = "main"
	rule.Access = "forum-owner"
	rule.Workspace = "forum"
	p.Chats[-20] = rule
	p.Chats[42] = telegram.Rule{Private: true, Profile: "main", Users: rule.Users, Admins: rule.Admins, Access: "owner-dm", Workspace: "owner"}
	owner := telegram.Scope{Kind: "dm", Chat: 42, Sender: 42, Profile: "main", Workspace: "owner", Bot: p.Bot, Access: "owner-dm"}
	g := New(db, func() telegram.Policy { return p }, nil)
	defer g.Close()
	g.yolo = true
	g.harness = &harness{guards: map[int64]func(context.Context) bool{-20: func(context.Context) bool { return true }}}
	g.RecallPath, _ = filepath.Abs("../../deploy/recall.py")
	must(t, g.AttachHistory(owner, home, filepath.Join(home, "history.json")))
	input(t, g, update(1, "이전 GPU 작업"))
	v, e := db.Claim(p)
	must(t, e)
	must(t, db.Finish(v, "GPU benchmark passed", nil, true))
	deliver(t, g, 801)
	for i, n := range []int64{7, 9} {
		u := update(2+int64(i), "/history GPU")
		u.Message.Thread = n
		input(t, g, u)
		d := deliver(t, g, 802+int64(i))
		if strings.Contains(d.Body, "benchmark") != (n == 7) || strings.Contains(d.Body, "실패") {
			t.Fatal(d.Body)
		}
	}
}
