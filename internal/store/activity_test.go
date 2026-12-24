package store

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"rolex/internal/telegram"
)

func TestRetiredPreviewStillRoutesReply(t *testing.T) {
	db, s, p := chatDB(t)
	v := chatTurn(t, db, s, p, 1, "run")
	ensure(t, db.TrackLive(v.Seq, 100))
	ensure(t, db.TrackLive(v.Seq, 101))
	ensure(t, db.RetireLive(v.Seq, 100))
	ensure(t, db.Finish(v, "answer", nil, true))
	d, err := db.TakeDelivery()
	ensure(t, err)
	ensure(t, db.CompleteDelivery(d, 102, false))
	ids, err := db.AnswerProgress(d, 102)
	ensure(t, err)
	if len(ids) != 1 || ids[0] != 101 {
		t.Fatal("stale cleanup", ids)
	}
	in := telegram.Input{Scope: s, Text: "follow-up", UpdateID: 2, MessageID: 103, ReplyID: 100}
	if ok, err := db.KnownReply(in); err != nil || !ok {
		t.Fatal("lost reply binding", err)
	}
	a, err := db.Accept(in)
	ensure(t, err)
	if !a.Queued || a.Job != v.Job {
		t.Fatal("lost reply in flight", a)
	}
}

func TestProgressQuestion(t *testing.T) {
	in := telegram.Input{Scope: telegram.Scope{Bot: "hermes_rolex_bot"}}
	for _, q := range []string{"언제끝나? @hermes_rolex_bot", "@hermes_rolex_bot 뭐하니", "지금 뭐 하고 있어?", "@HERMES_ROLEX_BOT 얼마나 남았어?", "끝났어?", "어디까지 됐니", "#496 진행 상황?", "??"} {
		in.Text = q
		if id, ok := progressQuestion(in); !ok || strings.HasPrefix(q, "#") && id != 496 {
			t.Error(q, id)
		}
	}
	for _, q := range []string{"언제끝나? 끝나면 다시 돌려", "이거 그만해", "일정 언제 끝나?", "뭐하니 이거 정리해", "@other 뭐하니", "이전 작업 이어서 해줘"} {
		in.Text = q
		if _, ok := progressQuestion(in); ok {
			t.Error(q)
		}
	}
	for _, x := range []telegram.Input{{FileID: "x"}, {Force: true}, {Wait: true}, {Command: "/job"}} {
		x.Text = "언제 끝나?"
		if _, ok := progressQuestion(x); ok {
			t.Fatal("explicit input lost")
		}
	}
}

func TestActivityDuringFollowupAndChat(t *testing.T) {
	db, s, p := chatDB(t)
	first := chatTurn(t, db, s, p, 1, "GPU에서 다시 측정")
	_, e := db.db.Exec(`INSERT INTO inbox(seq,bot,uid,scope,session,job,cmd,body,src,state)
 VALUES(2,'test_bot',-2,?,?,2,'/job','private handoff',1,'running'),
 (3,'test_bot',-3,?,?,3,'/job','private details',1,'background');
 INSERT INTO background(seq,parent,anchor,token,result,closed) VALUES(2,1,1,'token1',0,unixepoch());
 INSERT INTO background(seq,parent,anchor,token,started) VALUES(3,1,1,'token2',unixepoch()-120);
 INSERT INTO background_meta VALUES(3,'spec','GPU 재측정',1200);
 INSERT INTO background_policy VALUES(3,'steps',10,0,0,4)`, s.Key(), s.SessionKey(), s.Key(), s.SessionKey())
	ensure(t, e)
	ensure(t, db.TrackLive(2, 99))
	if id, exited := db.ActiveChild(first.Seq); id != 3 || exited {
		t.Fatal("missing live child", id, exited)
	}
	check := func(u, reply int64, q string) string {
		in := telegram.Input{Scope: s, Text: q, UpdateID: u, MessageID: u, Interrupt: true, ReplyID: reply}
		a, e := db.AcceptWithActivity(in, func(seq int64) (int, time.Time, time.Time) {
			return 9, time.Now().Add(-50 * time.Second), time.Now().Add(-time.Minute)
		})
		ensure(t, e)
		if a.Stop || a.Queued || a.CollectFor > 0 {
			t.Fatal("interrupted instead of answering", a)
		}
		d, e := db.TakeDelivery()
		ensure(t, e)
		if d.Command != "/status" || d.Source != u || strings.Contains(d.Body, "private") {
			t.Fatal(d)
		}
		ensure(t, db.CompleteDelivery(d, u+100, false))
		return d.Body
	}
	got := check(4, 0, "언제끝나? @test_bot")
	for _, want := range []string{"#1 · 대화 처리 중", "#2 · 백그라운드 후속 처리 중", "#3 · 백그라운드 실행 중", "4/10회", "GPU 재측정", "KST", "마지막 호출", "도구 9회"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %s in %s", want, got)
		}
	}
	got = check(5, 99, "@test_bot 뭐하니")
	if strings.Contains(got, "#3") || !strings.Contains(got, "#2 · 백그라운드 후속 처리 중") {
		t.Fatal(got)
	}
	if _, e = db.Claim(p); e != sql.ErrNoRows {
		t.Fatal("created extra model turn", e)
	}
	_, e = db.db.Exec("UPDATE background SET result=0 WHERE seq=3")
	ensure(t, e)
	if id, exited := db.ActiveChild(first.Seq); id != 3 || !exited {
		t.Fatal("missed pending follow-up")
	}
	if got = check(6, 0, "#3 언제 끝나?"); !strings.Contains(got, "후속 처리 대기") || strings.Contains(got, "실행 중") {
		t.Fatal(got)
	}
	ensure(t, db.Finish(first, "kept", nil, true))
}

func TestBackgroundConversationBridge(t *testing.T) {
	db, s, p := chatDB(t)
	done := func(v Turn, answer string) {
		v.Backend = "claude"
		ensure(t, db.Finish(v, answer, nil, true))
		d, e := db.TakeDelivery()
		ensure(t, e)
		ensure(t, db.CompleteDelivery(d, 100+v.Seq, false))
	}
	original := chatTurn(t, db, s, p, 1, "original question")
	done(original, "registered")
	_, e := db.db.Exec(`INSERT INTO inbox(seq,bot,uid,scope,session,job,cmd,body,src,state)
 VALUES(2,'test_bot',-2,?,?,2,'/job','evaluate images',1,'background');
 INSERT INTO background(seq,parent,anchor,token,started) VALUES(2,1,1,'abc',unixepoch())`, s.Key(), s.SessionKey())
	ensure(t, e)
	check := func(v *Turn, wants ...string) {
		v.Backend = "claude"
		h, e := db.BackgroundContext(v)
		ensure(t, e)
		if len(wants) == 0 && h != "" {
			t.Fatalf("stale or foreign work shared: %s", h)
		}
		for _, want := range wants {
			if !strings.Contains(h, want) {
				t.Fatalf("missing %s in %s", want, h)
			}
		}
	}
	later := chatTurn(t, db, s, p, 3, "only use the new data")
	check(&later, "evaluate images", "백그라운드 실행 중")
	done(later, "understood")
	_, e = db.db.Exec("UPDATE background SET result=0 WHERE seq=2")
	ensure(t, e)
	ensure(t, db.CloseBackground(Background{Seq: 2, Token: "abc"}))
	follow, e := db.Claim(p)
	ensure(t, e)
	check(&follow, "original question", "registered", "only use the new data", "understood")
	pending := chatTurn(t, db, s, p, 4, "also tell me")
	check(&pending, "후속 처리 중")
	ensure(t, db.Finish(follow, "final measurement", nil, true))
	check(&pending) // not sent yet
	d, e := db.TakeDelivery()
	ensure(t, e)
	ensure(t, db.CompleteDelivery(d, 200, false))
	check(&pending, "final measurement")
	foreign := pending
	foreign.Scope.Sender++
	check(&foreign)
	foreign = pending
	foreign.Scope.Thread++
	check(&foreign)
	done(pending, "seen")
	next := chatTurn(t, db, s, p, 5, "next")
	check(&next)
	next.Alternate = true
	check(&next, "final measurement")
	done(next, "other login")
	_, e = db.Accept(telegram.Input{Scope: s, Command: "/new", UpdateID: 6, MessageID: 6})
	ensure(t, e)
	_, e = db.Claim(p)
	ensure(t, e)
	reset := chatTurn(t, db, s, p, 7, "fresh")
	check(&reset)
}

func TestCleanupRequiresSuccessfulMatchingDelivery(t *testing.T) {
	db, s, p := chatDB(t)
	v := chatTurn(t, db, s, p, 1, "run")
	ensure(t, db.TrackLive(v.Seq, 100))
	ensure(t, db.Finish(v, "answer", nil, true))
	d, err := db.TakeDelivery()
	ensure(t, err)
	ensure(t, db.CompleteDelivery(d, 0, false))
	if ids, err := db.AnswerProgress(d, 999); err != nil || len(ids) != 0 {
		t.Fatal("ambiguous send must retain preview", ids, err)
	}
}
