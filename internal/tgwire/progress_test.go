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

func TestDeleteProgress(t *testing.T) {
	for _, ok := range []bool{true, false} {
		c := local(t, func(w http.ResponseWriter, r *http.Request) {
			var body map[string]int64
			if r.URL.Path != "/bot"+fakeToken+"/deleteMessage" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 2 || body["chat_id"] != -20 || body["message_id"] != 201 {
				t.Error("wrong deletion target")
			}
			fmt.Fprintf(w, `{"ok":true,"result":%t}`, ok)
		})
		s := telegram.Scope{Kind: "topic", Chat: -20, Thread: 7}
		if err := c.DeleteProgress(bounded(t), s, 201); (err == nil) != ok {
			t.Fatal(err)
		}
		if c.DeleteProgress(bounded(t), s, 0) == nil || c.DeleteProgress(bounded(t), telegram.Scope{}, 201) == nil {
			t.Fatal("accepted invalid scope or id")
		}
	}
}
