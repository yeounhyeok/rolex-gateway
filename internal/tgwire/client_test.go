package tgwire

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"rolex/internal/store"
	"rolex/internal/telegram"
)

const fakeToken = "11:unit_test"

func local(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Error("expected JSON POST")
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	c, err := New(fakeToken)
	if err != nil {
		t.Fatal(err)
	}
	c.endpoint = srv.URL + "/bot" + fakeToken + "/"
	c.http.Timeout = 2 * time.Second
	return c
}

func bounded(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestExactReply(t *testing.T) {
	for _, tc := range []struct {
		name           string
		scope          telegram.Scope
		responseThread int64
	}{
		{"named", telegram.Scope{Kind: "topic", Chat: -20, Thread: 7}, 7},
		{"general", telegram.Scope{Kind: "topic", Chat: -20, Thread: 1}, 101},
		{"group", telegram.Scope{Kind: "sender", Chat: -20}, 0},
		{"private", telegram.Scope{Kind: "dm", Chat: 42}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := local(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				want := map[string]any{
					"chat_id": float64(tc.scope.Chat), "text": "&lt;literal&gt; 🚀", "parse_mode": "HTML", "disable_notification": false,
					"reply_parameters": map[string]any{"message_id": float64(101), "allow_sending_without_reply": false},
				}
				if tc.name == "named" {
					want["message_thread_id"] = float64(7)
				}
				var got map[string]any
				if r.URL.Path != "/bot"+fakeToken+"/sendMessage" || json.NewDecoder(r.Body).Decode(&got) != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("unexpected send: %v", got)
				}
				fmt.Fprintf(w, `{"ok":true,"result":{"message_id":201,"chat":{"id":%d},"message_thread_id":%d,"reply_to_message":{"message_id":101}}}`, tc.scope.Chat, tc.responseThread)
			})
			id, err := c.Send(bounded(t), store.Delivery{Source: 101, Scope: tc.scope, Body: "<literal> 🚀"})
			if id != 201 || err != nil || calls.Load() != 1 {
				t.Fatal(id, err, calls.Load())
			}
		})
	}
}

func TestNoFallback(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"missing topic", 400, `{"ok":false,"description":"message thread not found"}`},
		{"redirect", 302, ""},
		{"server error", 502, `{"ok":true,"result":{"message_id":201,"chat":{"id":-20},"message_thread_id":7}}`},
		{"denied", 200, `{"ok":false,"description":"11:unit_test","result":{"message_id":201,"chat":{"id":-20},"message_thread_id":7}}`},
		{"missing id", 200, `{"ok":true,"result":{"chat":{"id":-20},"message_thread_id":7}}`},
		{"wrong chat", 200, `{"ok":true,"result":{"message_id":201,"chat":{"id":-21},"message_thread_id":7}}`},
		{"wrong thread", 200, `{"ok":true,"result":{"message_id":201,"chat":{"id":-20},"message_thread_id":8}}`},
		{"wrong reply", 200, `{"ok":true,"result":{"message_id":201,"chat":{"id":-20},"message_thread_id":7,"reply_to_message":{"message_id":102}}}`},
		{"truncated", 200, `{"ok":true,"result":`},
		{"disconnect", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := local(t, func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) > 1 {
					w.WriteHeader(500)
					return
				}
				if tc.status == 0 {
					panic(http.ErrAbortHandler)
				}
				w.Header().Set("Location", "/fallback")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			d := store.Delivery{Source: 101, Scope: telegram.Scope{Kind: "topic", Chat: -20, Thread: 7}, Body: "hello"}
			id, err := c.Send(bounded(t), d)
			if id != 0 || err == nil || strings.Contains(err.Error(), fakeToken) || calls.Load() != 1 {
				t.Fatal(id, err, calls.Load())
			}
		})
	}
}

func TestTypingDestination(t *testing.T) {
	for _, s := range []telegram.Scope{{Kind: "topic", Chat: -20, Thread: 470}, {Kind: "topic", Chat: -20, Thread: 1}, {Kind: "dm", Chat: 42}} {
		var calls atomic.Int32
		c := local(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			var got map[string]any
			want := map[string]any{"chat_id": float64(s.Chat), "action": "typing"}
			if s.Thread > 1 {
				want["message_thread_id"] = float64(s.Thread)
			}
			if !strings.HasSuffix(r.URL.Path, "/sendChatAction") || json.NewDecoder(r.Body).Decode(&got) != nil || !reflect.DeepEqual(got, want) {
				t.Error("wrong action", got)
			}
			fmt.Fprint(w, `{"ok":true,"result":true}`)
		})
		if c.Typing(bounded(t), s) != nil || c.Typing(bounded(t), telegram.Scope{Kind: "topic", Chat: -20}) == nil || calls.Load() != 1 {
			t.Fatal("bad action or invalid scope sent")
		}
	}
}

func TestRestartNoticeOwnerDMOnly(t *testing.T) {
	var calls atomic.Int32
	c := local(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil || r.URL.Path != "/bot"+fakeToken+"/sendMessage" || len(body) != 2 || body["text"] != store.RestartMessage || body["chat_id"] != float64(42) {
			t.Error("unexpected restart message", body)
		}
		fmt.Fprintf(w, `{"ok":true,"result":{"message_id":73,"from":{"id":11,"is_bot":true},"chat":{"id":42,"type":"private"},"text":%q}}`, store.RestartMessage)
	})
	ctx := bounded(t)
	owner := telegram.Scope{Kind: "dm", Chat: 42, Sender: 42, Access: "owner-dm"}
	for _, bad := range []telegram.Scope{{Kind: "dm", Chat: 42, Sender: 17, Access: "owner-dm"}, {Kind: "topic", Chat: -10, Thread: 7, Sender: 42, Access: "owner-dm"}, {Kind: "dm", Chat: 42, Sender: 42}} {
		if c.RestartNotice(ctx, bad) != telegram.Denied {
			t.Fatal("invalid destination accepted")
		}
	}
	if err := c.RestartNotice(ctx, owner); err != nil || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
}
