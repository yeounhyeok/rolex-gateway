package tgwire

import (
	"encoding/json"
	"fmt"
	"net/http"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"sync/atomic"
	"testing"
)

func TestPrivateHistoryTransport(t *testing.T) {
	var n atomic.Int32
	c := local(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Chat    int64 `json:"chat_id"`
			Protect bool  `json:"protect_content"`
			Paid    *bool `json:"allow_paid_broadcast"`
			Preview struct {
				Off bool `json:"is_disabled"`
			} `json:"link_preview_options"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Chat != 42 || !body.Protect || body.Paid == nil || *body.Paid || !body.Preview.Off {
			t.Error("unsafe request")
		}
		id := 11
		if n.Add(1) > 1 {
			id = 12
		}
		fmt.Fprintf(w, `{"ok":true,"result":{"message_id":7,"text":"result","chat":{"type":"private","id":42},"from":{"id":%d,"is_bot":true},"reply_to_message":{"message_id":6,"from":{"id":42},"chat":{"id":42}}}}`, id)
	})
	d := store.Delivery{Source: 6, Scope: telegram.Scope{Kind: "dm", Chat: 42, Sender: 42}, Command: "/history", Body: "result"}
	if id, e := c.Send(bounded(t), d); e != nil || id != 7 {
		t.Fatal(e)
	}
	if _, e := c.Send(bounded(t), d); e == nil {
		t.Fatal("wrong bot")
	}
	d.Scope.Kind = "topic"
	d.Scope.Chat = -20
	d.Scope.Thread = 7
	if _, e := c.Send(bounded(t), d); e == nil || n.Load() != 2 {
		t.Fatal("group send")
	}
}
