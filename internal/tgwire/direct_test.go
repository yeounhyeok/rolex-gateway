package tgwire

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
)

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
