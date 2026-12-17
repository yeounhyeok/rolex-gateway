package tgwire

import (
	"encoding/json"
	"fmt"
	"net/http"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPickerWire(t *testing.T) {
	var calls atomic.Int32
	c := local(t, func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Reply struct {
				Rows telegram.Keyboard `json:"inline_keyboard"`
			} `json:"reply_markup"`
			Query string `json:"callback_query_id"`
		}
		if json.NewDecoder(r.Body).Decode(&b) != nil {
			t.Error("bad payload")
		}
		n := calls.Add(1)
		if strings.HasSuffix(r.URL.Path, "/answerCallbackQuery") {
			if b.Query != "click" {
				t.Error("bad ack")
			}
			fmt.Fprint(w, `{"ok":true,"result":true}`)
			return
		}
		if b.Reply.Rows == nil || n < 4 && (len(b.Reply.Rows) != 1 || b.Reply.Rows[0][0].Data != "rx:1:home") || n == 4 && len(b.Reply.Rows) != 0 {
			t.Error("markup", n)
		}
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":22,"from":{"id":11,"is_bot":true},"chat":{"id":-9},"message_thread_id":470,"is_topic_message":true}}`)
	})
	ctx := bounded(t)
	s := telegram.Scope{Kind: "topic", Chat: -9, Thread: 470}
	keys := telegram.Keyboard{{{Text: "클릭", Data: "rx:1:home"}}}
	id, e := c.SendWithKeys(ctx, store.Delivery{Scope: s, Source: 5, Body: "select"}, keys)
	if e != nil || id != 22 || c.AnswerButton(ctx, "click", "") != nil || c.EditMenu(ctx, s, id, telegram.Menu{Text: "choose", Keys: keys}) != nil || c.EditMenu(ctx, s, id, telegram.Menu{Text: "done"}) != nil || calls.Load() != 4 {
		t.Fatal(e)
	}
}
