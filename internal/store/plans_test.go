package store

import (
	"path/filepath"
	"rolex/internal/telegram"
	"testing"
)

func TestRollingPlanChoice(t *testing.T) {
	var history []measurement
	for i := 0; i < 8; i++ {
		focused := preferFocused(history)
		if focused != (i%2 == 0) {
			t.Fatal("unbalanced sampling", i)
		}
		cost := int64(1000)
		if focused {
			cost = 700
		}
		history = append([]measurement{{focused, false, cost, 100}}, history...)
	}
	if !preferFocused(history) {
		t.Fatal("missed savings")
	}
	if preferFocused(append([]measurement{{true, true, 1, 1}}, history...)) {
		t.Fatal("ignored failure")
	}
	for i := range history {
		if history[i].focused {
			history[i].ms = 140
		}
	}
	if preferFocused(history) {
		t.Fatal("slow plan")
	}
	for i := range history {
		if history[i].focused {
			history[i].ms = 100
			history[i].tokens = 950
		}
	}
	if preferFocused(history) {
		t.Fatal("insufficient improvement")
	}
	for range 10 {
		history = append([]measurement{{false, false, 1000, 100}}, history...)
	}
	if !preferFocused(history) {
		t.Fatal("never rechecks decision")
	}
}

func TestPlanScopeDeliveryAndFeedback(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	db, e := Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	turn := Turn{Scope: telegram.Scope{Bot: "bot", Kind: "dm", Chat: 42, Sender: 42}, Seq: 1, Backend: "claude", Model: "sonnet", Resume: true}
	plan := db.ChoosePlan(turn, "linux-status")
	if !plan.Focused {
		t.Fatal("missing initial plan")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, e = db.db.Exec(`INSERT INTO inbox(seq,bot,uid,scope,cmd,body,src,state) VALUES(1,'bot',1,?,'','test',10,'done'); INSERT INTO outbox(seq,body) VALUES(1,'ok')`, turn.Scope.Key())
	must(e)
	must(db.RecordPlan(turn, plan, []byte(`{"input_tokens":5,"cache_creation_input_tokens":40,"cache_read_input_tokens":500,"output_tokens":85}`), true, 105, 1))
	if n, _ := db.PlanCounts(turn.Scope, turn.Backend, turn.Model); n != 0 {
		t.Fatal("undelivered turn counted")
	}
	d, e := db.TakeDelivery()
	must(e)
	must(db.CompleteDelivery(d, 101, false))
	db.Close()
	db, e = Open(dir)
	must(e)
	defer db.Close()
	turn.Seq++
	if n, f := db.PlanCounts(turn.Scope, turn.Backend, turn.Model); n != 1 || f != 1 {
		t.Fatal(n, f)
	}
	if db.ChoosePlan(turn, plan.Kind).Focused {
		t.Fatal("history lost")
	}
	other := turn
	other.Scope.Sender++
	if !db.ChoosePlan(other, plan.Kind).Focused {
		t.Fatal("foreign history")
	}
	must(db.CorrectPrevious(other))
	if n, _ := db.PlanCounts(turn.Scope, turn.Backend, turn.Model); n != 1 {
		t.Fatal("foreign correction")
	}
	must(db.CorrectPrevious(turn))
	if n, _ := db.PlanCounts(turn.Scope, turn.Backend, turn.Model); n != 0 || db.ChoosePlan(turn, plan.Kind).Focused {
		t.Fatal("correction not applied")
	}
	var sum int
	must(db.db.QueryRow("SELECT fresh + generated FROM plan_samples").Scan(&sum))
	if sum != 130 {
		t.Fatal("incorrect token count", sum)
	}
}

func TestCodexTurnDelta(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v := Turn{Seq: 2, Backend: "codex", Native: "thread", Resume: true}
	total := []byte(`{"total":{"inputTokens":1300,"cachedInputTokens":1050,"outputTokens":140}}`)
	if _, ok := db.turnUsage(v, total); ok {
		t.Fatal("missing baseline")
	}
	_, err = db.db.Exec(`INSERT INTO bindings(scope,job,native) VALUES('s',0,'thread');
 INSERT INTO inbox(seq,bot,uid,scope,cmd,body,src,state) VALUES(1,'bot',1,'s','','test',10,'done');
 INSERT INTO confirmed_turns VALUES(1,'thread','codex');
 INSERT INTO usage VALUES(1,'{"total":{"inputTokens":1000,"cachedInputTokens":900,"outputTokens":100}}')`)
	if err != nil {
		t.Fatal(err)
	}
	if u, ok := db.turnUsage(v, total); !ok || u != (NativeUsage{Input: 150, Read: 150, Output: 40}) {
		t.Fatal(u, ok)
	}
	for _, raw := range []string{`{"total":{"inputTokens":101,"cachedInputTokens":100,"outputTokens":1}}`, `{"total":{"inputTokens":2000,"outputTokens":300}}`, `{"total":{"inputTokens":1500,"cachedInputTokens":1800,"outputTokens":500}}`} {
		if _, ok := db.turnUsage(v, []byte(raw)); ok {
			t.Fatal("bad totals")
		}
	}
}

func TestDirectTurnCountersAndLegacyFallback(t *testing.T) {
	db, err := Open(t.TempDir() + "/state")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v := Turn{Seq: 2, Backend: "codex", Native: "thread", Resume: true}
	stats := []byte(`{"total":{"inputTokens":8629248},"turn":{"inputTokens":2835148,"cachedInputTokens":2724675,"outputTokens":20798}}`)
	if u, ok := db.turnUsage(v, stats); !ok || u.Input != 110473 || u.Output != 20798 {
		t.Fatal(u, ok)
	}
	_, err = db.db.Exec(`INSERT INTO bindings(scope,job,native) VALUES('s',0,'thread');
 INSERT INTO inbox(seq,bot,uid,scope,cmd,body,src,state) VALUES(1,'bot',1,'s','','test',10,'done');
 INSERT INTO confirmed_turns VALUES(1,'thread','codex');
 INSERT INTO usage VALUES(1,'{"total":{"inputTokens":2000,"cachedInputTokens":1800,"outputTokens":200},"turn":{},"rpcTotal":{"inputTokens":1000,"cachedInputTokens":900,"outputTokens":100}}')`)
	if err != nil {
		t.Fatal(err)
	}
	if u, ok := db.turnUsage(v, []byte(`{"total":{"inputTokens":1300,"cachedInputTokens":1050,"outputTokens":140}}`)); !ok || u.Input != 150 || u.Output != 40 {
		t.Fatal(u, ok)
	}
}
