package tgwire

import (
	"encoding/json"
	"fmt"
	"net/http"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"testing"
)

func TestSilentProgress(t *testing.T) {
	c := local(t, func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if json.NewDecoder(r.Body).Decode(&payload) != nil || payload["disable_notification"] != true || payload["message_thread_id"] != float64(7) {
			t.Error("not silent in original topic")
		}
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":201,"chat":{"id":-20},"message_thread_id":7}}`)
	})
	if _, e := c.Send(bounded(t), store.Delivery{Source: 101, ProgressID: 1, Scope: telegram.Scope{Kind: "topic", Chat: -20, Thread: 7}, Body: "진행 중"}); e != nil {
		t.Fatal(e)
	}
}
