package store

import (
	"rolex/internal/telegram"
	"strings"
	"testing"
)

func TestExplicitCounters(t *testing.T) {
	const sample = `{"input_tokens":1,"output_tokens":4,"cache_read_input_tokens":0,"cache_creation_input_tokens":17,"other":{}}`
	if v, e := parseUsage(sample); e != nil || v != (NativeUsage{1, 0, 17, 4}) {
		t.Fatal(v, e)
	}
	for _, s := range []string{"null", "{}", `{"input_tokens":1}`, strings.Replace(sample, "17", "null", 1), strings.Replace(sample, "17", "-1", 1), strings.Replace(sample, "17", "1.7", 1), strings.Replace(sample, "17", "99999999999999999999999", 1)} {
		if _, e := parseUsage(s); e != ErrUnmetered {
			t.Fatal("bad counter")
		}
	}
}

func TestStatusUsageWindows(t *testing.T) {
	db, scope, _ := chatDB(t)
	const now, day = 1000000, 86400
	const cl = `{"input_tokens":3,"cache_creation_input_tokens":2,"cache_read_input_tokens":4,"output_tokens":1}`
	const cx = `{"turn":{"inputTokens":22,"cachedInputTokens":19,"outputTokens":5},"total":{"inputTokens":200000}}`
	const agy = `{"agy_version":2,"input_tokens":21,"cache_creation_input_tokens":0,"cache_read_input_tokens":401,"output_tokens":9}`
	var n int
	add := func(s telegram.Scope, slot string, age int, stats, state string, job int) {
		t.Helper()
		n++
		_, err := db.db.Exec(`INSERT INTO inbox(seq,bot,uid,scope,session,job,cmd,body,src,state,created) VALUES(?,?,?,?,?,?,'','',1,'done',?)`, n, s.Bot, n, s.Key(), s.SessionKey(), job, now-age)
		ensure(t, err)
		_, err = db.db.Exec("INSERT INTO turn_account VALUES(?,?)", n, slot)
		ensure(t, err)
		if state == "redirected" {
			_, err = db.db.Exec("UPDATE inbox SET state=? WHERE seq=?", state, n)
			ensure(t, err)
			_, err = db.db.Exec("INSERT INTO partial_usage VALUES(?,3,7,10)", n)
			ensure(t, err)
			return
		}
		_, err = db.db.Exec("INSERT INTO outbox VALUES(?,'',?,1)", n, state)
		ensure(t, err)
		if stats != "" {
			_, err = db.db.Exec("INSERT INTO usage VALUES(?,?)", n, stats)
			ensure(t, err)
		}
	}
	add(scope, "Claude-1-new", day, cl, "sent", 1)
	add(scope, "Claude-1-new", day+1, cl, "sent", 0)
	add(scope, "Claude-2-new", 7*day, cl, "sent", 0)
	add(scope, "Claude-2-new", 7*day+1, cl, "sent", 0)
	add(scope, "anthropic-api", 0, cl, "sent", 0)
	add(scope, "anthropic-api", 1, cl, "pending", 0)
	add(scope, "anthropic-api", -1, cl, "sent", 0)
	add(scope, "agy", 0, agy, "sent", 0)
	add(scope, "agy", 1, cl, "sent", 0)
	add(scope, "codex", 5, cx, "sent", 0)
	add(scope, "codex", 20, `{"total":{"inputTokens":90,"cachedInputTokens":10,"outputTokens":5}}`, "sent", 0)
	add(scope, "codex", day+15, "", "sent", 0)
	add(scope, "codex", day, "", "redirected", 0)
	add(scope, "codex", day+1, "", "redirected", 0)
	peer := scope
	peer.Sender++
	add(peer, "codex", 1, cx, "sent", 0)
	add(peer, "codex", 2, "", "redirected", 0)
	peer.Bot = "different"
	add(peer, "codex", 3, cx, "sent", 0)
	got, err := db.StatusUsage(scope, false, now)
	ensure(t, err)
	want := map[string]TokenUsage{
		"Claude-1-new":  {Fresh: 5, Cached: 4, Output: 1, Count: 1, Week: 20},
		"Claude-2-new":  {Week: 10},
		"anthropic-api": {Fresh: 5, Cached: 4, Output: 1, Count: 1, Week: 10},
		"agy":           {Fresh: 21, Cached: 401, Output: 9, Count: 1, Week: 431, Missing: 1, WeekMissing: 1},
		"codex":         {Fresh: 3, Cached: 19, Output: 5, Count: 1, Week: 27, Missing: 1, WeekMissing: 2},
	}
	for slot, v := range want {
		if got.Slots[slot] != v {
			t.Fatalf("%s got %+v, want %+v", slot, got.Slots[slot], v)
		}
	}
	if len(got.Slots) != len(want) || got.Interrupted != 1 || got.PartialTokens != 20 {
		t.Fatal(got)
	}
	all, err := db.StatusUsage(scope, true, now)
	ensure(t, err)
	if all.Slots["codex"].Day() != 54 || all.Interrupted != 2 || all.PartialTokens != 40 {
		t.Fatal(all)
	}
}
