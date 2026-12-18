package gateway

import (
	"context"
	"os"
	"path/filepath"
	"rolex/internal/backend/codex"
	"rolex/internal/continuity"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"testing"
)

func TestScopeRouteAndHandoff(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "db"))
	g := New(db, policy, func(store.Turn) (session.Stream, error) { return stub{}, nil })
	defer g.Close()
	g.yolo = true
	g.harness = &harness{}
	g.model = "sonnet"
	must(t, g.EnableRouting(codex.Config{Default: "gpt-test", Models: []string{"gpt-test", "gpt-other"}}))
	msg := func(id int64, x string) { input(t, g, update(id, x)) }
	take := func(seq int64, b string) store.Turn {
		v, e := db.Claim(policy())
		must(t, e)
		if v.Seq != seq || v.Backend != b || len(v.Merged) > 0 {
			t.Fatal("wrong selection", seq, v.Seq, v.Backend)
		}
		if v.Backend == "" {
			v.Backend = "claude"
		}
		return v
	}
	msg(1, "alpha")
	msg(2, "/backend codex")
	msg(3, "beta")
	msg(4, "/model gpt-other")
	msg(5, "gamma")
	other := update(6, "/model")
	other.Message.Thread = 9
	input(t, g, other)
	a := take(1, "")
	a.ModelLabel = answerModelLabel("claude", "claude-sonnet-5-5", "sonnet")
	must(t, db.Finish(a, "alpha-ok", nil, true))
	for id := int64(1); id <= 4; id++ {
		d, e := db.TakeDelivery()
		must(t, e)
		if d.Seq == 1 && (d.ModelLabel != "Claude Sonnet 5.5" || d.Body != "alpha-ok") || d.Seq != 1 && d.ModelLabel != "" {
			t.Fatal("model label crossed replies", d)
		}
		if d.Seq == 4 && !strings.Contains(d.Body, "gpt-other") || d.Seq == 6 && !strings.Contains(d.Body, "claude · sonnet") {
			t.Fatal(d.Body)
		}
		must(t, db.CompleteDelivery(d, id, false))
	}
	b := take(3, "codex")
	if b.Model != "gpt-test" {
		t.Fatal(b.Model)
	}
	body, e := db.Handoff(b)
	must(t, e)
	if !strings.Contains(body, "alpha-ok") || strings.Contains(body, "Sonnet 5.5") {
		t.Fatal(body)
	}
	must(t, db.PinCodex(&b, "fake"))
	must(t, db.BindCodex(b, "test-id"))
	must(t, db.Finish(b, "beta-ok", nil, true))
	c := take(5, "codex")
	must(t, db.PinCodex(&c, "fake"))
	if c.Model != "gpt-other" || c.Thread != "test-id" || !c.Resume {
		t.Fatal("lost native thread")
	}
	body, e = db.Handoff(c)
	must(t, e)
	if body != "" {
		t.Fatal("duplicated handoff")
	}
	must(t, db.Finish(c, "gamma-ok", nil, true))
	msg(7, "/job build")
	msg(8, "/backend claude")
	job := take(7, "codex")
	if job.Model != "gpt-other" || job.Job == 0 {
		t.Fatal("job changed")
	}
	must(t, db.Finish(job, "result", nil, true))
	msg(9, "/new")
	reset := take(9, "")
	if reset.Native != "" {
		t.Fatal("reset")
	}
	msg(10, "fresh")
	fresh := take(10, "claude")
	if fresh.Native == a.Native || fresh.Resume {
		t.Fatal("generation reused")
	}
	body, e = db.Handoff(fresh)
	must(t, e)
	if body != "" {
		t.Fatal("history after /new")
	}
}
func TestFollowupToolMode(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "state"))
	g := New(db, policy, nil)
	defer g.Close()
	g.routing = true
	for n, step := range []struct {
		q, engine   string
		local, want bool
	}{
		{"ino 호스트 확인", "claude", true, true},
		{"ㄱㄱ", "claude", false, true},
		{"상태 확인해봐", "claude", false, true},
		{"ssh 접속 확인", "claude", false, true},
		{"다시 확인해줘", "claude", false, true},
		{"계속", "codex", false, false},
		{"웹 검색 해줘", "claude", true, false},
		{"계속", "claude", false, false},
		{"도메인", "codex", true, true},
		{"해봐", "codex", false, true},
		{"서버 최신 뉴스", "codex", false, false},
		{"서버 설정", "codex", true, true},
		{"서울 날씨", "codex", false, false},
	} {
		input(t, g, update(int64(n+1), step.q))
		v, e := db.Claim(policy())
		must(t, e)
		v.Backend = step.engine
		g.setWebMode(&v, v.Text, step.local)
		if v.LocalOnly != step.want {
			t.Fatalf("mode %d: %t", n, v.LocalOnly)
		}
		must(t, db.Finish(v, "ok", nil, true))
	}
}
func TestTopicGuideReuse(t *testing.T) {
	db := fresh(t, filepath.Join(t.TempDir(), "db"))
	g := New(db, policy, nil)
	defer g.Close()
	for seq, want := range []bool{true, false, true, true} {
		input(t, g, update(int64(seq+1), "test"))
		v, e := db.Claim(policy())
		must(t, e)
		guide := g.topicGuide(&v, seq == 2)
		if (guide != "") != want {
			t.Fatal("unexpected guide", seq)
		}
		v.Compacted = seq == 2
		must(t, db.Finish(v, "ok", nil, true))
	}
}

func TestReferenceBudgetAndDedup(t *testing.T) {
	root := t.TempDir()
	must(t, os.Mkdir(filepath.Join(root, "docs"), 0700))
	must(t, os.WriteFile(filepath.Join(root, "docs/ino.md"), []byte("# ino chat.yeoun.org on n4200 and qwen"), 0600))
	db := fresh(t, filepath.Join(root, "db"))
	p := policy()
	r := p.Chats[-20]
	r.Profile = "main"
	p.Chats[-20] = r
	g := New(db, func() telegram.Policy { return p }, nil)
	defer g.Close()
	g.harness = &harness{lib: &continuity.Library{Repo: root}}
	g.history = &privateHistory{}
	for n := int64(1); n <= 4; n++ {
		input(t, g, update(n, "chat.yeoun.org 를 ino 에서 호스팅하는거 어때"))
		turn, e := db.Claim(p)
		must(t, e)
		g.ground(context.Background(), &turn, turn.Text)
		if !turn.LocalOnly || strings.Contains(turn.Text, "n4200") != (n == 1 || n == 4) {
			t.Fatal(n, turn.Text)
		}
		turn.Compacted = n == 3
		must(t, db.Finish(turn, "done", nil, true))
	}
}
