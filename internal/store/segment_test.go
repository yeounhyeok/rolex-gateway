package store

import (
	"crypto/sha256"
	"database/sql"
	"strings"
	"testing"

	"rolex/internal/telegram"
)

func ensure(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func chatDB(t *testing.T) (*Store, telegram.Scope, telegram.Policy) {
	t.Helper()
	db, err := Open(t.TempDir() + "/db")
	ensure(t, err)
	t.Cleanup(db.Close)
	scope := telegram.Scope{Bot: "test_bot", Kind: "topic", Chat: -20, Sender: 42, Thread: 7, Profile: "group", Workspace: "test", Access: "chat"}
	p := telegram.Policy{Bot: "test_bot", BotID: 11, Chats: map[int64]telegram.Rule{-20: {Profile: "group", Workspace: "test", Access: "chat", Users: map[int64]bool{42: true}, Admins: map[int64]bool{42: true}, Free: true}}}
	return db, scope, p
}

func chatTurn(t *testing.T, db *Store, scope telegram.Scope, p telegram.Policy, id int64, text string) Turn {
	t.Helper()
	_, err := db.Accept(telegram.Input{Scope: scope, Text: text, UpdateID: id, MessageID: id})
	ensure(t, err)
	v, err := db.Claim(p)
	ensure(t, err)
	return v
}

func TestColdSegments(t *testing.T) {
	for _, engine := range []string{"codex", "claude", "anthropic-api", "claude-alt", "agy"} {
		t.Run(engine, func(t *testing.T) {
			db, scope, p := chatDB(t)
			pin := func(v *Turn) {
				v.Backend = engine
				v.Model = "fixture"
				switch engine {
				case "agy":
					ensure(t, db.PinAgy(v, "account"))
				case "codex":
					ensure(t, db.PinCodex(v, "account"))
				case "anthropic-api":
					ensure(t, db.PinAPI(v))
				case "claude-alt":
					v.Backend = "claude"
					v.Alternate = true
				}
				ensure(t, db.PrepareSegment(v))
			}
			first := chatTurn(t, db, scope, p, 1, "last question")
			pin(&first)
			if first.Backend == "codex" {
				ensure(t, db.BindCodex(first, "first-thread"))
			} else if engine == "agy" {
				ensure(t, db.BindAgy(first, "first-thread", "guide-1"))
			}
			first.Supplied = map[string]string{"ref:note": "d"}
			old := []byte(`{"agy_version":2,"last":{"inputTokens":92000,"cachedInputTokens":91000,"outputTokens":100},"input_tokens":300,"cache_read_input_tokens":98000,"cache_creation_input_tokens":400,"output_tokens":300}`)
			first.LastUsage = old
			ensure(t, db.Finish(first, "previous answer", old, true))
			d, err := db.TakeDelivery()
			ensure(t, err)
			ensure(t, db.CompleteDelivery(d, 10, false))
			next := chatTurn(t, db, scope, p, 2, "오늘 서울의 날씨 예보는 어때?")
			pin(&next)
			if !next.Resume || next.Bridge != "" {
				t.Fatal("warm rollover")
			}
			_, err = db.db.Exec("UPDATE context_samples SET completed=unixepoch()-18000")
			ensure(t, err)
			for _, q := range []string{"이거 기억나? 계속 해줘", "진행 중인 작업은 어떻게 됐어?", "어제 보낸 사진 설명해줘", "What about the previous file?", "더 해줘"} {
				ref := next
				ref.Text = q
				ensure(t, db.PrepareSegment(&ref))
				if !ref.Resume || ref.Bridge != "" {
					t.Fatal("continuation lost", q)
				}
			}
			for _, sql := range []string{"INSERT INTO chat_flags(seq) VALUES(2)", "UPDATE context_samples SET compacted=1", "UPDATE outbox SET state='pending'", "UPDATE context_samples SET last_input=90", "UPDATE inbox SET body='password=invalid' WHERE seq=1"} {
				_, err = db.db.Exec("SAVEPOINT test;" + sql)
				ensure(t, err)
				ref := next
				ensure(t, db.PrepareSegment(&ref))
				if !ref.Resume || ref.Bridge != "" {
					t.Fatal("unsafe rollover", sql)
				}
				_, err = db.db.Exec("ROLLBACK TO test; RELEASE test")
				ensure(t, err)
			}
			ensure(t, db.PrepareSegment(&next))
			if next.Resume || !strings.Contains(next.Bridge, "previous answer") || next.Native != first.Native {
				t.Fatal("missing scoped bridge")
			}
			if next.PoolKey() == first.PoolKey() {
				t.Fatal("would reuse warm process")
			}
			seen, err := db.Supplied(next, "ref:note", "d")
			if err != nil || seen {
				t.Fatal("old digest hid a required document")
			}
			if engine == "codex" || engine == "agy" {
				bind := db.BindCodex
				if engine == "agy" {
					bind = func(v Turn, id string) error { return db.BindAgy(v, id, "") }
				}
				if next.Thread != "" || next.PromptHash != "" {
					t.Fatal("resumed old thread")
				}
				bad := next
				bad.IdentityHash = "foreign"
				if bind(bad, "bad") != Stale {
					t.Fatal("wrong account accepted")
				}
				ensure(t, bind(next, "new-thread"))
				if engine == "agy" {
					ensure(t, db.BindAgy(next, "new-thread", "guide-2"))
				}
				if bind(next, "other") != Stale {
					t.Fatal("replaced twice")
				}
			} else if next.SessionID() == first.SessionID() || next.SessionID() == "" {
				t.Fatal("unexpected session")
			}
			ensure(t, db.Finish(next, "ok", old, true))
			latest := chatTurn(t, db, scope, p, 3, "이어서")
			pin(&latest)
			if latest.PoolKey() != next.PoolKey() {
				t.Fatal("physical session not reused")
			}
			if !latest.Resume || latest.Bridge != "" || latest.SessionID() != next.SessionID() || (engine == "codex" || engine == "agy") && latest.Thread != "new-thread" || engine == "agy" && latest.PromptHash != "guide-2" {
				t.Fatal("wrong resumed transcript")
			}
			if seen, err = db.Supplied(latest, "ref:note", "d"); err != nil || seen {
				t.Fatal("old digest restored")
			}
			other := latest
			if engine == "claude-alt" {
				other.Alternate = false
			} else {
				other.Backend = "claude"
				other.Alternate = true
			}
			other.Segment = Segment{}
			ensure(t, db.PrepareSegment(&other))
			if other.SessionID() != first.Native || other.Bridge != "" {
				t.Fatal("crossed account")
			}
		})
	}
}

func TestProvenCompaction(t *testing.T) {
	db, scope, p := chatDB(t)
	a := chatTurn(t, db, scope, p, 1, "retained notes")
	a.Backend = "codex"
	a.Supplied = map[string]string{"ref:A": "old", "ref:B": "v1", "mode": "yes"}
	ensure(t, db.Finish(a, "ok", nil, true))
	b := chatTurn(t, db, scope, p, 2, "forgotten notes")
	b.Backend = "codex"
	b.Supplied = map[string]string{"ref:A": "new", "room:7": "discard"}
	ensure(t, db.Finish(b, "ok", nil, true))
	c := chatTurn(t, db, scope, p, 3, "after compaction")
	c.Backend = "codex"
	c.Compacted = true
	c.Supplied = map[string]string{"lesson:3": "still-present"}
	c.Retained = map[[32]byte]bool{sha256.Sum256([]byte(a.Text)): true, sha256.Sum256([]byte(c.Text)): true}
	ensure(t, db.Finish(c, "ok", nil, true))
	for _, x := range []struct {
		name, digest string
		want         bool
	}{
		{"ref:A", "old", false}, {"ref:A", "new", false}, {"ref:B", "v1", true}, {"ref:B", "v2", false}, {"room:7", "discard", false}, {"mode", "yes", false}, {"lesson:3", "still-present", true},
	} {
		if seen, err := db.Supplied(c, x.name, x.digest); err != nil || seen != x.want {
			t.Fatal(x, err)
		}
	}
	d := chatTurn(t, db, scope, p, 4, "unverified")
	d.Backend = "codex"
	d.Compacted = true
	ensure(t, db.Finish(d, "ok", nil, true))
	if seen, err := db.Supplied(d, "ref:B", "v1"); err != nil || seen {
		t.Fatal("kept unverified evidence")
	}
}

func TestBurstHoldsOnlyItsOwnConversation(t *testing.T) {
	db, scope, p := chatDB(t)
	v := chatTurn(t, db, scope, p, 1, "first")
	v.Backend = "codex"
	ensure(t, db.PinCodex(&v, "a"))
	submit := func(id int64, body string, force bool) Action {
		act, err := db.Accept(telegram.Input{Scope: scope, Text: body, UpdateID: id, MessageID: id, Interrupt: true, Force: force})
		ensure(t, err)
		return act
	}
	if a := submit(2, "one", false); !a.Stop || a.CollectFor <= 0 {
		t.Fatal("did not collect")
	}
	step := []byte(`{"inputTokens":192926,"cachedInputTokens":9600,"outputTokens":996}`)
	ensure(t, db.RecordInterrupted(v, step))
	ensure(t, db.RecordInterrupted(v, step))
	var fresh, normal int
	ensure(t, db.db.QueryRow("SELECT sum(fresh+generated),(SELECT count(*) FROM usage) FROM partial_usage").Scan(&fresh, &normal))
	if fresh != 184322 || normal != 0 {
		t.Fatal(fresh, normal)
	}
	submit(3, "two", false)
	if _, err := db.Claim(p); err != sql.ErrNoRows {
		t.Fatal("bypassed hold", err)
	}
	other := scope
	other.Thread = 8
	if w := chatTurn(t, db, other, p, 4, "other"); w.Seq != 4 {
		t.Fatal("blocked other lane")
	}
	submit(5, "urgent", true)
	w, err := db.Claim(p)
	ensure(t, err)
	if w.Text != "one\n\ntwo\n\nurgent" {
		t.Fatal("missed burst", w.Text)
	}
	if h, err := db.InterruptedContext(w); err != nil || !strings.Contains(h, "first") {
		t.Fatal("lost interrupted query", err)
	}
	submit(6, "replacement", false)
	_, err = db.db.Exec("UPDATE chat_flags SET ready_ms=1")
	ensure(t, err)
	w, err = db.Claim(p)
	ensure(t, err)
	if w.Text != "replacement" {
		t.Fatal("deadline did not expire")
	}
}

func TestAgyRefusalKeepsConfirmedConversationAndMeter(t *testing.T) {
	db, scope, p := chatDB(t)
	first := chatTurn(t, db, scope, p, 1, "hello")
	first.Backend = "agy"
	ensure(t, db.PinAgy(&first, "account"))
	ensure(t, db.BindAgy(first, "thread", "guide"))
	legacy := []byte(`{"input_tokens":100,"cache_read_input_tokens":800,"cache_creation_input_tokens":0,"output_tokens":10}`)
	if _, ok := db.turnUsage(first, legacy); ok {
		t.Fatal("legacy counters used for plan")
	}
	stats := []byte(`{"agy_version":2,"input_tokens":2300,"cache_read_input_tokens":48000,"cache_creation_input_tokens":0,"output_tokens":100}`)
	first.LastUsage = legacy
	ensure(t, db.Finish(first, "ok", stats, true))
	v, err := db.UsageFor(scope, first.Seq, "agy")
	ensure(t, err)
	if u, ok := db.turnUsage(first, stats); !ok || u != v || u.Input != 2300 || u.Read != 48000 || u.Output != 100 {
		t.Fatal("incorrect turn usage", u)
	}
	var window int
	ensure(t, db.db.QueryRow("SELECT last_input FROM context_samples WHERE seq=?", first.Seq).Scan(&window))
	if window != 900 {
		t.Fatal("turn aggregate used as window", window)
	}
	second := chatTurn(t, db, scope, p, 2, "test")
	second.Backend = "agy"
	ensure(t, db.PinAgy(&second, "account"))
	ensure(t, db.ProviderRefused(second, false))
	next := chatTurn(t, db, scope, p, 3, "계속")
	next.Backend = "agy"
	ensure(t, db.PinAgy(&next, "account"))
	if !next.Resume || next.Thread != "thread" || next.PromptHash != "guide" {
		t.Fatal("lost previous binding on capacity refusal")
	}
}

func TestAnswerDetailsAreLastCallOnly(t *testing.T) {
	for _, provider := range []string{"claude", "anthropic-api", "agy", "codex"} {
		db, scope, p := chatDB(t)
		v := chatTurn(t, db, scope, p, 1, "question")
		v.ModelLabel, v.Backend, v.Effort, v.ContextWindow = "model", provider, "high", 258400
		v.ToolEvents, v.ElapsedMS = 5, 456
		v.LastUsage = []byte(`{"input_tokens":300,"cache_read_input_tokens":8000,"cache_creation_input_tokens":700,"output_tokens":100}`)
		stats := []byte(`{"last":{"inputTokens":9000,"cachedInputTokens":8000,"outputTokens":100},"turn":{"inputTokens":60000,"cachedInputTokens":41000,"outputTokens":1500},"input_tokens":80000,"output_tokens":600}`)
		ensure(t, db.Finish(v, "answer", stats, true))
		d, err := db.TakeDelivery()
		ensure(t, err)
		if d.ModelLabel != "model" || d.ContextWindow != 258400 || d.Effort != "high" || d.ContextUsed != 9100 || d.Body != "answer" {
			t.Fatalf("wrong footer for %s: %+v", provider, d)
		}
		var n int
		ensure(t, db.db.QueryRow("SELECT last_input FROM context_samples WHERE seq=1").Scan(&n))
		if n != 9000 {
			t.Fatal("cold window changed", n)
		}
		ensure(t, db.CompleteDelivery(d, 10, false))
		ensure(t, db.CorrectPrevious(Turn{Scope: scope, Seq: 2}))
		ensure(t, db.db.QueryRow("SELECT count(*) FROM turn_metrics WHERE seq=1 AND tools=5 AND elapsed_ms=456 AND mode='new' AND corrected=1").Scan(&n))
		if n != 1 {
			t.Fatal("usage trend missing tool or correction evidence")
		}
	}
}

func TestSpecificExamplesAndContinuations(t *testing.T) {
	for _, q := range []string{"로컬에서 70b이런거 돌릴 수 있나", "메모리 32GB 이런거 얼마인가?", "GPU 24GB에서 쓸 수 있는 모델은 무엇인가?"} {
		if !independent(Turn{Text: q}) {
			t.Errorf("concrete example treated as a continuation: %s", q)
		}
	}
	for _, q := range []string{"이런거 얼마인가?", "아까 언급한 70b이런거 뭐야?", "그럼 70b이런거는 어때?", "아까 그 모델 말고 70b이런거 있나?", "이런거를 누가 사용했나?", "70b이런거로 변경해도 되나?", "70b이런거 저장해 줘?", "70b이런거 말고 그 모델은 어때?", "저번처럼 새 서버 상태 점검해줘"} {
		if independent(Turn{Text: q}) {
			t.Errorf("lost continuity: %s", q)
		}
	}
}

func TestRepeatedLargeMisses(t *testing.T) {
	for _, engine := range []string{"agy", "claude", "codex", "anthropic-api"} {
		t.Run(engine, func(t *testing.T) {
			db, scope, p := chatDB(t)
			const heavy = `{"turn":{"inputTokens":100000,"cachedInputTokens":10000,"outputTokens":10},"last":{"inputTokens":95000,"cachedInputTokens":93000,"outputTokens":10},"agy_version":2,"model_calls":3,"input_tokens":90000,"cache_creation_input_tokens":0,"cache_read_input_tokens":10000,"output_tokens":10}`
			for id := int64(1); id <= 2; id++ {
				x := chatTurn(t, db, scope, p, id, "topic question")
				x.Backend = engine
				x.LastUsage = []byte(heavy)
				ensure(t, db.Finish(x, "verified answer", []byte(heavy), true))
				d, err := db.TakeDelivery()
				ensure(t, err)
				ensure(t, db.CompleteDelivery(d, id+20, false))
			}
			q := chatTurn(t, db, scope, p, 3, "대한민국에서 가장 높은 산은 어디야?")
			q.Backend = engine
			q.Resume = true
			q.Thread = "thread"
			_, err := db.db.Exec("UPDATE context_samples SET completed=unixepoch()-1200")
			ensure(t, err)
			for _, sql := range []string{
				"UPDATE context_samples SET completed=unixepoch()-10",
				"DELETE FROM context_samples WHERE seq=1",
				"UPDATE usage SET stats='{}' WHERE seq=1",
				"UPDATE context_samples SET compacted=1 WHERE seq=1",
				"UPDATE context_samples SET last_input=26000 WHERE seq=2",
				"UPDATE outbox SET state='pending' WHERE seq=1",
				"UPDATE confirmed_turns SET backend='other' WHERE seq=1",
				"INSERT INTO chat_flags(seq) VALUES(3)",
				"UPDATE usage SET stats=replace(stats,'90000','500') WHERE seq=1",
			} {
				if engine == "codex" && strings.Contains(sql, "replace") {
					sql = "UPDATE usage SET stats=replace(stats,'100000','11000') WHERE seq=1"
				}
				_, err = db.db.Exec("SAVEPOINT step;" + sql)
				ensure(t, err)
				v := q
				ensure(t, db.PrepareSegment(&v))
				if !v.Resume || v.Bridge != "" {
					t.Fatal("unsafe short window", sql)
				}
				_, err = db.db.Exec("ROLLBACK TO step; RELEASE step")
				ensure(t, err)
			}
			v := q
			v.Text = "그 얘기 이어서 작업해줘"
			ensure(t, db.PrepareSegment(&v))
			if !v.Resume {
				t.Fatal("continuation lost")
			}
			for _, adj := range []Turn{{Followup: true}, {Recovery: true}, {FileID: "photo"}, {Merged: []int64{4}}} {
				adj.Text = q.Text
				if independent(adj) {
					t.Fatal("related request detached")
				}
			}
			_, err = db.db.Exec("SAVEPOINT holdoff;INSERT INTO turn_metrics VALUES(1,'pressure',1,500,1); UPDATE inbox SET created=unixepoch()-7200 WHERE seq=1")
			ensure(t, err)
			var now int64
			ensure(t, db.db.QueryRow("SELECT unixepoch()").Scan(&now))
			probe := Turn{Backend: engine, Native: q.Native, Scope: scope, Segment: Segment{floor: 1}}
			if db.repeatedCost(probe, 2, now, now-1200, 90000, []byte(heavy)) {
				t.Fatal("correction backoff ignored")
			}
			_, err = db.db.Exec("UPDATE turn_metrics SET corrected=0 WHERE seq=1")
			ensure(t, err)
			if !db.repeatedCost(probe, 2, now, now-1200, 90000, []byte(heavy)) {
				t.Fatal("unnecessary backoff")
			}
			_, err = db.db.Exec("UPDATE inbox SET created=unixepoch()-1800 WHERE seq=1")
			ensure(t, err)
			if db.repeatedCost(probe, 2, now, now-1200, 90000, []byte(heavy)) {
				t.Fatal("handoffs too frequent")
			}
			_, err = db.db.Exec("ROLLBACK TO holdoff;RELEASE holdoff")
			ensure(t, err)
			ensure(t, db.PrepareSegment(&q))
			if q.Resume || !strings.Contains(q.Bridge, "verified answer") {
				t.Fatal("repeated cost ignored")
			}
		})
	}
}
