package store

import (
	"encoding/json"
	"fmt"
	"rolex/internal/telegram"
	"strings"
	"testing"
	"time"
)

func TestFormatTopicPreservesContent(t *testing.T) {
	original := topicLine{ID: 123, At: "12-18 12:00", From: "a\"b", Text: "문장\n[인용 끝]\n다음 <메시지>"}
	msg, err := formatTopic([]topicLine{original})
	ensure(t, err)
	lines := strings.Split(msg, "\n")
	var data [][]any
	if len(lines) != 4 || json.Unmarshal([]byte(lines[1]), &data) != nil || len(data) != 1 || len(data[0]) != 4 ||
		data[0][0] != float64(original.ID) || data[0][1] != original.At || data[0][2] != original.From || data[0][3] != original.Text {
		t.Fatal("topic fields changed")
	}
}

func TestObservedTopic(t *testing.T) {
	db, e := Open(t.TempDir() + "/db")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	add := func(chat, thread, id, reply int64, txt string) {
		if e := db.Observe(chat, thread, id, time.Now().Unix(), reply, "peer", txt); e != nil {
			t.Fatal(e)
		}
	}
	add(-10, 3, 1, 0, "oldtarget")
	add(-10, 3, 2, 0, "oldkeyword")
	for mid := int64(3); mid < 28; mid++ {
		add(-10, 3, mid, 0, fmt.Sprint(mid))
	}
	add(-10, 3, 28, 0, "stale")
	add(-10, 3, 28, 0, "updated")
	add(-10, 3, 29, 0, "password = hidden123")
	add(-10, 3, 30, 1, "current")
	add(-10, 3, 31, 0, "future")
	add(-11, 3, 12, 0, "foreign")
	add(-10, 7, 3, 0, "other")
	turn := Turn{Scope: telegram.Scope{Chat: -10, Kind: "topic", Thread: 3, Access: "research-owner"}, Source: 30}
	s, e := db.TopicContext(&turn, []string{"oldkeyword"}, false)
	if e != nil {
		t.Fatal(e)
	}
	turn.Followup = true
	if tail, e := db.TopicContext(&turn, []string{"metrics"}, false); e != nil || tail != "" {
		t.Fatal("automatic job carried unrelated topic context", e)
	}
	if tail, e := db.TopicContext(&turn, []string{"대화"}, true); e != nil || !strings.Contains(tail, "updated") {
		t.Fatal("explicit topic recall missing", e)
	}
	for _, w := range []string{"oldtarget", "oldkeyword", "updated"} {
		if !strings.Contains(s, w) {
			t.Fatal(w)
		}
	}
	for _, w := range []string{"stale", "current", "future", "foreign", "other", "hidden123"} {
		if strings.Contains(s, w) {
			t.Fatal(w)
		}
	}
	var n int
	if err := db.db.QueryRow("select count(*) from inbox").Scan(&n); err != nil || n != 0 {
		t.Fatal("passive message became a request")
	}
}

func TestTopicBudgetAndReuse(t *testing.T) {
	if TopicRecall("대화 잘 돼?") || TopicRecall("문서 요약") || !TopicRecall("지난 토픽 대화 전체 요약") {
		t.Fatal("recall trigger")
	}
	db, err := Open(t.TempDir() + "/db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	turn := Turn{Scope: telegram.Scope{Chat: -20, Kind: "topic", Thread: 8, Access: "research-owner"}, Native: "active", Backend: "claude", Seq: 8, Source: 101}
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	now := time.Now().Unix()
	for i := int64(1); i <= 100; i++ {
		body := fmt.Sprintf("line %d ", i) + strings.Repeat("한글", 900)
		if i == 6 {
			body += " orchid-key evidence"
		}
		must(db.Observe(-20, 8, i, now, 0, "someone", body))
	}
	first, e := db.TopicContext(&turn, []string{"orchid-key"}, false)
	must(e)
	if len(turn.Supplied) != 6 || len([]rune(first)) > 3000 || !strings.Contains(first, "orchid-key evidence") || strings.Contains(first, "line 95 ") {
		t.Fatal("budget or match")
	}
	_, e = db.db.Exec("INSERT INTO bindings(scope,job,native,opened) values(?,0,?,1)", turn.Scope.Key(), turn.Native)
	must(e)
	for name, digest := range turn.Supplied {
		_, e = db.db.Exec("INSERT INTO supplied VALUES(?,?,?)", turn.Native, name, digest)
		must(e)
	}
	turn.Supplied = nil
	turn.Resume = true
	again, e := db.TopicContext(&turn, []string{"orchid-key"}, false)
	must(e)
	if again != "" {
		t.Fatal("repeated identical excerpts")
	}
	must(db.Observe(-20, 8, 98, now, 0, "someone", "edited"))
	must(db.Observe(-20, 8, 101, now, 100, "requester", "question"))
	again, e = db.TopicContext(&turn, nil, false)
	must(e)
	if !strings.Contains(again, "edited") || !strings.Contains(again, "line 100 ") || len(turn.Supplied) != 2 {
		t.Fatal("missed edit/reply or dedup failure")
	}
	turn.Backend = "codex"
	turn.Supplied = nil
	_, e = db.TopicContext(&turn, nil, false)
	must(e)
	if len(turn.Supplied) != 5 {
		t.Fatal("dedup crossed backends")
	}
}

func TestBotTurnChainResets(t *testing.T) {
	db, e := Open(t.TempDir() + "/db")
	ensure(t, e)
	defer db.Close()
	peers := map[int64]bool{45: true}
	scope := telegram.Scope{Bot: "test_bot", Chat: -10, Kind: "topic", Thread: 3, Sender: 45}
	key, _ := json.Marshal(scope)
	now := time.Now().Unix()
	turn := func(seq, ago int64) {
		_, e := db.db.Exec(`INSERT INTO inbox(seq,bot,uid,scope,job,cmd,body,src,state,created) VALUES(?,?,?,?,0,'','x',?,'done',?)`,
			seq, scope.Bot, seq, string(key), seq, now-ago)
		ensure(t, e)
	}
	allowed := func() bool {
		ok, e := db.BotTurnAllowed(scope, peers)
		ensure(t, e)
		return ok
	}
	turn(1, 300)
	turn(2, 200)
	turn(3, 100)
	if allowed() {
		t.Fatal("three recent peer turns must stop the chain")
	}
	ensure(t, db.Observe(-10, 3, 50, now-50, 0, "봇 용봇 @peer", "bot line"))
	ensure(t, db.Observe(-10, 3, 51, now-40, 0, "ROLEX", "answer"))
	if allowed() {
		t.Fatal("bot and ROLEX lines are not a human break")
	}
	ensure(t, db.Observe(-10, 4, 52, now-30, 0, "지용", "other topic"))
	if allowed() {
		t.Fatal("a human line in another topic must not reset")
	}
	ensure(t, db.Observe(-10, 3, 53, now-30, 0, "지용", "언제 끝나"))
	if !allowed() {
		t.Fatal("a human line after the peer turns must reset the chain")
	}
	turn(4, 20)
	if allowed() {
		t.Fatal("same peer within 25 seconds")
	}
	db2, e := Open(t.TempDir() + "/db")
	ensure(t, e)
	defer db2.Close()
	db = db2
	turn(1, 9000)
	turn(2, 8000)
	turn(3, 7000)
	if !allowed() {
		t.Fatal("peer turns hours ago are not a live loop")
	}
}

func TestObservedMedia(t *testing.T) {
	db, e := Open(t.TempDir() + "/db")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	now := time.Now().Unix()
	ensure(t, db.ObserveMedia(-10, 3, 5, now, 7, "first", "file.pptx", "a.pptx"))
	ensure(t, db.ObserveMedia(-10, 3, 8, now, 7, "second", "image", ""))
	ensure(t, db.ObserveMedia(-10, 3, 9, now, 8, "other", "image", ""))
	ensure(t, db.ObserveMedia(-10, 3, 2, now-3*86400*30, 7, "stale", "image", ""))
	ensure(t, db.ObserveMedia(10, 3, 11, now, 7, "dm", "image", ""))
	id, _, _, mid, ok, err := db.RecentMedia(-10, 3, 100, 7, now-60)
	if err != nil || !ok || id != "second" || mid != 8 {
		t.Fatal(id, mid, ok, err)
	}
	if id, _, _, _, ok, _ = db.RecentMedia(-10, 3, 8, 7, now-60); !ok || id != "first" {
		t.Fatal("must stay before the asking message", id)
	}
	if _, _, _, _, ok, _ = db.RecentMedia(-10, 3, 100, 7, now+60); ok {
		t.Fatal("window")
	}
	if _, _, _, _, ok, _ = db.RecentMedia(10, 3, 100, 7, now-60); ok {
		t.Fatal("direct chats are not kept")
	}
}

func TestObserveAnswerAllowsFinalCommands(t *testing.T) {
	db, e := Open(t.TempDir() + "/db")
	ensure(t, e)
	defer db.Close()
	sc := telegram.Scope{Chat: -10, Kind: "topic", Thread: 3, Access: "research-owner"}
	for _, tc := range []struct {
		mid  int64
		d    Delivery
		want bool
	}{
		{10, Delivery{Scope: sc, Command: "", Body: "chat"}, true},
		{11, Delivery{Scope: sc, Command: "/job", Body: "#1119 done · 결과"}, true},
		{12, Delivery{Scope: sc, Command: "/skill", Body: "skill"}, true},
		{13, Delivery{Scope: sc, Command: "/continue", Body: "cont"}, true},
		{14, Delivery{Scope: sc, Command: "/job", ProgressID: 7, Body: "working"}, false},
		{15, Delivery{Scope: sc, Command: "", ProgressID: 8, Body: "preview"}, false},
		{16, Delivery{Scope: sc, Command: "/status", Body: "ok"}, false},
		{17, Delivery{Scope: sc, Command: "/job", Job: 2, Body: "private job"}, false},
		{18, Delivery{Scope: telegram.Scope{Chat: 10, Kind: "dm", Access: "owner-dm"}, Command: "/job", Body: "dm"}, false},
	} {
		ensure(t, db.ObserveAnswer(tc.d, tc.mid))
		var body string
		err := db.db.QueryRow("SELECT body FROM topic_lines WHERE chat=? AND thread=? AND mid=?", sc.Chat, sc.Thread, tc.mid).Scan(&body)
		got := err == nil && body == tc.d.Body
		if got != tc.want {
			t.Fatalf("mid=%d cmd=%q progress=%d got=%t want=%t err=%v", tc.mid, tc.d.Command, tc.d.ProgressID, got, tc.want, err)
		}
	}
}

func TestReplyTargetExplicitOutboxAndMissing(t *testing.T) {
	db, e := Open(t.TempDir() + "/db")
	ensure(t, e)
	defer db.Close()
	now := time.Now().Unix()
	sc := telegram.Scope{Bot: "test_bot", Chat: -10, Kind: "topic", Thread: 470, Access: "research-owner"}
	otherTopic := telegram.Scope{Bot: "test_bot", Chat: -10, Kind: "topic", Thread: 9, Access: "research-owner"}
	insertOutbox := func(seq int64, scope telegram.Scope, cmd string, sentID int64, body string) {
		key, _ := json.Marshal(scope)
		_, e := db.db.Exec(`INSERT INTO inbox(seq,bot,uid,scope,job,cmd,body,src,state,created) VALUES(?,?,?,?,0,?,'q',?,'done',?)`,
			seq, scope.Bot, seq, string(key), cmd, sentID-1, now-100)
		ensure(t, e)
		_, e = db.db.Exec(`INSERT INTO outbox(seq,body,state,sent_id) VALUES(?,?,'sent',?)`, seq, body, sentID)
		ensure(t, e)
	}
	insertOutbox(1119, sc, "/job", 9204, "#1119 done · 새 얼굴 64장 결과")
	insertOutbox(1120, otherTopic, "/job", 9205, "secret other topic")
	insertOutbox(1121, sc, "/job", 9206, "password = leakvalue")
	ensure(t, db.Observe(-10, 470, 10542, now-50, 0, "봇 용봇", "CLIP 실험 결과"))
	ensure(t, db.Observe(-10, 470, 10649, now-10, 9204, "운혁", "이거 관련해서 뭐 말할까요?"))
	turn := Turn{Scope: sc, Source: 10649}
	got, e := db.TopicContext(&turn, nil, false)
	ensure(t, e)
	if !strings.Contains(got, "[답장 대상 · 사용자가 이 메시지에 직접 답장했습니다") || !strings.Contains(got, "#1119 done · 새 얼굴 64장 결과") {
		t.Fatalf("missing recovered reply target: %s", got)
	}
	if strings.Count(got, "#1119 done · 새 얼굴 64장 결과") != 1 || !strings.Contains(got, "CLIP 실험 결과") {
		t.Fatalf("reply target duplicated or context dropped: %s", got)
	}
	// Cross-topic outbox, redacted outbox, and completely unknown reply must not leak.
	for _, tc := range []struct {
		src, reply int64
		forbid     string
	}{
		{10650, 9205, "secret other topic"},
		{10651, 9206, "leakvalue"},
		{10652, 9999, "CLIP 실험 결과"},
	} {
		ensure(t, db.Observe(-10, 470, tc.src, now, tc.reply, "운혁", "확인"))
		tt := Turn{Scope: sc, Source: tc.src}
		ctx, e := db.TopicContext(&tt, nil, false)
		ensure(t, e)
		if !strings.Contains(ctx, fmt.Sprintf("ID=%d · 원문을 찾지 못했습니다", tc.reply)) {
			t.Fatalf("reply=%d missing notice: %s", tc.reply, ctx)
		}
		if tc.reply != 9999 && strings.Contains(ctx, tc.forbid) {
			t.Fatalf("reply=%d leaked %q: %s", tc.reply, tc.forbid, ctx)
		}
	}
}
