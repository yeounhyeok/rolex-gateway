package tgwire

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestDedicatedIdentity(t *testing.T) {
	var calls atomic.Int32
	for _, tc := range []struct {
		name, webhook string
		pass          bool
	}{{"hermes_rolex_bot", "", false}, {"other_bot", "", false}, {"rolex_test_bot", "set", false}, {"rolex_test_bot", "", true}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			switch r.URL.Path {
			case "/getMe":
				fmt.Fprint(w, `{"ok":true,"result":{"id":10,"is_bot":true,"username":"rolex_test_bot"}}`)
			case "/getWebhookInfo":
				fmt.Fprintf(w, `{"ok":true,"result":{"url":%q,"pending_update_count":0}}`, tc.webhook)
			default:
				t.Error("unwanted operation")
			}
		}))
		c := &Client{botID: 10, http: srv.Client(), endpoint: srv.URL + "/"}
		err := c.VerifyDedicated(context.Background(), 10, tc.name)
		srv.Close()
		if (err == nil) != tc.pass {
			t.Fatal("unexpected grant")
		}
		if tc.name == "hermes_rolex_bot" && calls.Load() != 0 {
			t.Fatal("production contacted")
		}
	}
}
