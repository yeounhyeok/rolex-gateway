package tgwire

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"rolex/internal/telegram"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDirectStartupPoll(t *testing.T) {
	var n atomic.Int32
	c := local(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Timeout *int }
		json.NewDecoder(r.Body).Decode(&req)
		want := 18
		if n.Add(1) == 1 {
			want = 0
		}
		if req.Timeout == nil || *req.Timeout != want {
			t.Error("wrong poll timeout")
		}
		fmt.Fprint(w, `{"ok":true,"result":[]}`)
	})
	for range 2 {
		if err := c.PollDirect(bounded(t), nil); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDirectCommitBoundary(t *testing.T) {
	var n atomic.Int32
	c := local(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Offset int64 }
		json.NewDecoder(r.Body).Decode(&req)
		if n.Add(1) == 2 && req.Offset != 10 {
			t.Error("advanced beyond uncommitted update")
		}
		fmt.Fprint(w, `{"ok":true,"result":[{"update_id":9,"message":{"chat":{"id":-7}}},{"update_id":10,"callback_query":{"message":{"chat":{"id":-8}}}}]}`)
	})
	fail := errors.New("queue busy")
	var calls int
	ingest := func(u Incoming, b json.RawMessage) error {
		calls++
		if calls == 2 {
			return fail
		}
		if *u.ID == 10 && u.ChatID() != -8 {
			t.Fatal("routing")
		}
		return nil
	}
	if c.PollDirect(bounded(t), ingest) != fail || c.PollDirect(bounded(t), ingest) != nil || calls != 3 || c.offset != 11 {
		t.Fatal("failed handoff")
	}
}
func TestForumMembership(t *testing.T) {
	for _, cse := range []struct {
		n, id    int
		expected bool
	}{{2, 42, true}, {2, 44, false}, {3, 42, false}} {
		c := local(t, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/getChatMemberCount") {
				fmt.Fprintf(w, `{"ok":true,"result":%d}`, cse.n)
				return
			}
			fmt.Fprintf(w, `{"ok":true,"result":{"status":"creator","user":{"id":%d}}}`, cse.id)
		})
		if c.PrivateForum(-1, 42)(bounded(t)) != cse.expected {
			t.Fatal("unexpected audience")
		}
	}
}

func TestMemberGuard(t *testing.T) {
	for _, tc := range []struct {
		status     string
		bot, allow bool
	}{{"member", true, true}, {"creator", true, true}, {"member", false, false}, {"left", true, false}, {"kicked", true, false}} {
		c := local(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"ok":true,"result":{"status":%q,"user":{"id":43,"is_bot":%t}}}`, tc.status, tc.bot)
		})
		guard := c.MemberGuard(-11, map[int64]bool{43: true})
		s := telegram.Scope{Kind: "topic", Chat: -11, Sender: 43}
		if guard(bounded(t), s) != tc.allow {
			t.Fatal(tc)
		}
		s.Sender = 44
		if guard(bounded(t), s) {
			t.Fatal("unknown sender")
		}
	}
}
