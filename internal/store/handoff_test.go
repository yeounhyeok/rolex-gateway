package store

import (
	"context"
	"encoding/json"
	"errors"
	"rolex/internal/telegram"
	"strings"
	"testing"
	"time"
)

func TestSwitchKeepsLongDeliveredPairs(t *testing.T) {
	db, scope, p := chatDB(t)
	send := func(id int64, q, a string) {
		v := chatTurn(t, db, scope, p, id, q)
		v.Backend = "claude"
		ensure(t, db.Finish(v, a, nil, true))
		d, err := db.TakeDelivery()
		ensure(t, err)
		ensure(t, db.CompleteDelivery(d, id+100, false))
	}
	// These are the observed lengths of the two exchanges, without their text.
	q1, a1 := strings.Repeat("원", 726), strings.Repeat("답", 1190)
	q2, a2 := strings.Repeat("질", 30), strings.Repeat("글", 1075)
	send(1, q1, a1)
	send(2, q2, a2)
	v := chatTurn(t, db, scope, p, 3, "이어서 해줘")
	v.Backend = "codex"
	h, err := db.Handoff(v)
	ensure(t, err)
	pos := -1
	for _, s := range []string{q1, a1, q2, a2} {
		i := strings.Index(h, s)
		if i <= pos || strings.Count(h, s) != 1 {
			t.Fatalf("lost or reordered an exchange, handoff size %d", len([]rune(h)))
		}
		pos = i
	}
}

func decodeExchanges(t *testing.T, body string) []exchange {
	t.Helper()
	var items []exchange
	lines := strings.Split(body, "\n")
	if len(lines) != 4 || json.Unmarshal([]byte(lines[1]), &items) != nil {
		t.Fatal("invalid or missing handoff")
	}
	return items
}

func TestSwitchOlderTurnsAndReturn(t *testing.T) {
	db, s, p := chatDB(t)
	run := func(id int64, b, q, a string) Turn {
		v := chatTurn(t, db, s, p, id, q)
		v.Backend = b
		ensure(t, db.Finish(v, a, nil, true))
		d, err := db.TakeDelivery()
		ensure(t, err)
		ensure(t, db.CompleteDelivery(d, id+10, false))
		return v
	}
	for i := int64(1); i <= 7; i++ {
		run(i, "codex", "start"+strings.Repeat("사", 5000)+"end", "초기"+strings.Repeat("례", 5000)+"결론")
	}
	back := chatTurn(t, db, s, p, 8, "continue")
	back.Backend = "claude"
	body, err := db.Handoff(back)
	ensure(t, err)
	items := decodeExchanges(t, body)
	if len(items) != 6 || items[0].Seq != 2 || items[5].Seq != 7 || len([]rune(body)) > 20000 || !strings.Contains(body, "--turn") || !strings.Contains(body, "--before-turn") {
		t.Fatal("wrong history budget")
	}
	for _, item := range items {
		if !strings.HasPrefix(item.Question, "start") || !strings.HasSuffix(item.Question, "end") || !strings.HasPrefix(item.Answer, "초기") || !strings.HasSuffix(item.Answer, "결론") {
			t.Fatal("lost head or tail")
		}
	}
	ensure(t, db.Finish(back, "new answer", nil, true))
	d, err := db.TakeDelivery()
	ensure(t, err)
	ensure(t, db.CompleteDelivery(d, 22, false))
	alternate := run(9, "claude-alt", "end", "password=do-not-share")
	back = chatTurn(t, db, s, p, 10, "back")
	back.Backend = "codex"
	body, err = db.Handoff(back)
	ensure(t, err)
	items = decodeExchanges(t, body)
	if len(items) != 2 || items[0].Seq != 8 || items[1].Seq != alternate.Seq || strings.Contains(body, "do-not-share") {
		t.Fatal("crossed gap or exposed credential")
	}
	back.Scope.Thread++
	if h, e := db.Handoff(back); e != nil || h != "" {
		t.Fatal("wrong scope")
	}
	back.Scope = s
	back.Job = 10
	if h, e := db.Handoff(back); e != nil || h != "" {
		t.Fatal("crossed job")
	}
}

func TestSwitchDeliveryRace(t *testing.T) {
	for _, delivered := range []bool{true, false} {
		db, s, p := chatDB(t)
		v := chatTurn(t, db, s, p, 1, "question")
		v.Backend = "claude"
		ensure(t, db.Finish(v, "delivered", nil, true))
		w := chatTurn(t, db, s, p, 2, "go on")
		w.Backend = "codex"
		if h, pending, e := db.readHandoff(w); e != nil || !pending || h != "" {
			t.Fatal("pending answer transferred")
		}
		d, err := db.TakeDelivery()
		ensure(t, err)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		_, err = db.AwaitHandoff(ctx, w)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("wait did not respect cancellation", err)
		}
		var id int64
		if delivered {
			id = 101
		}
		ctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
		done := make(chan error, 1)
		go func() { done <- db.CompleteDelivery(d, id, false) }()
		h, err := db.AwaitHandoff(ctx, w)
		cancel()
		ensure(t, err)
		ensure(t, <-done)
		if strings.Contains(h, "delivered") != delivered {
			t.Fatal("wrong delivery status")
		}
	}
}

func TestSwitchDuringCorrectionAndMerge(t *testing.T) {
	db, s, p := chatDB(t)
	v := chatTurn(t, db, s, p, 1, "original task")
	v.Backend = "claude"
	accept := func(id int64, in telegram.Input) {
		in.Scope = s
		in.UpdateID = id
		in.MessageID = id
		_, err := db.Accept(in)
		ensure(t, err)
	}
	accept(2, telegram.Input{Command: "/model", Backend: "codex", Model: "gpt-test", Reply: "ok", FromPicker: true})
	accept(3, telegram.Input{Text: "keep going", Interrupt: true, Force: true})
	accept(4, telegram.Input{Text: "only on test data"})
	next, err := db.Claim(p)
	ensure(t, err)
	h, err := db.InterruptedContext(next)
	ensure(t, err)
	if next.Backend != "codex" || !strings.Contains(h, "original task") || strings.Contains(h, "gpt-test") {
		t.Fatal("dropped redirected user after switch")
	}
	if err := db.Finish(v, "incomplete", nil, true); err != Stale {
		t.Fatal("stale answer accepted")
	}
	ensure(t, db.Finish(next, "ok", nil, true))
	d, err := db.TakeDelivery()
	ensure(t, err)
	ensure(t, db.CompleteDelivery(d, 34, false))
	w := chatTurn(t, db, s, p, 5, "switch")
	w.Backend = "claude"
	h, err = db.Handoff(w)
	ensure(t, err)
	items := decodeExchanges(t, h)
	if len(items) != 1 || items[0].Question != "keep going\n\nonly on test data" || strings.Contains(h, "incomplete") {
		t.Fatal("merged input missing or aborted output leaked")
	}
}
