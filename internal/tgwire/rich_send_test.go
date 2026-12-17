package tgwire

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"testing"
)

// A formatting rejection is retried once as plain text; any other 400 is not.
func TestFormatFallback(t *testing.T) {
	for name, tc := range map[string]struct {
		desc  string
		calls int
		ok    bool
	}{"parse": {"Bad Request: can't parse entities", 2, true}, "other": {"Bad Request: message thread not found", 1, false}} {
		t.Run(name, func(t *testing.T) {
			var modes []any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var b map[string]any
				_ = json.NewDecoder(r.Body).Decode(&b)
				modes = append(modes, b["parse_mode"])
				if len(modes) == 1 {
					w.WriteHeader(400)
					_, _ = w.Write([]byte(`{"ok":false,"description":"` + tc.desc + `"}`))
					return
				}
				_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":9,"chat":{"id":42,"type":"private"},"from":{"id":7,"is_bot":true},"text":"x"}}`))
			}))
			defer srv.Close()
			c, _ := New("7:abc")
			c.endpoint = srv.URL + "/"
			c.http = srv.Client()
			_, err := c.Send(context.Background(), store.Delivery{Scope: telegram.Scope{Kind: "dm", Chat: 42, Sender: 42}, Source: 5, Body: "**a**"})
			if (err == nil) != tc.ok || len(modes) != tc.calls || tc.ok && modes[1] != nil || modes[0] != "HTML" {
				t.Fatalf("err=%v modes=%v", err, modes)
			}
			_ = strings.TrimSpace
		})
	}
}
