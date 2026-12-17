package tgwire

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sync/atomic"
	"testing"

	"rolex/internal/store"
	"rolex/internal/telegram"
)

func checkPoll(t *testing.T, r *http.Request, offset int64) {
	t.Helper()
	var req struct {
		Offset         *int64
		Limit, Timeout int
		Allowed        []string `json:"allowed_updates"`
	}
	if r.URL.Path != "/bot"+fakeToken+"/getUpdates" || json.NewDecoder(r.Body).Decode(&req) != nil ||
		req.Offset == nil || *req.Offset != offset || req.Limit < 1 || req.Limit > 100 || req.Timeout <= 0 ||
		!reflect.DeepEqual(req.Allowed, []string{"message"}) {
		t.Errorf("bad getUpdates request, want offset %d: %+v", offset, req)
	}
}

func TestOffsetStopsAtFailedIngest(t *testing.T) {
	const batch = `{"ok":true,"result":[
		{"update_id":40,"message":{"message_id":100}},
		{"update_id":42,"edited_message":{"message_id":101}},
		{"update_id":43,"message":{"message_id":102}},
		{"update_id":44,"message":{"message_id":103}}]}`
	for _, failure := range []error{errors.New("commit failed"), telegram.Denied} {
		t.Run(failure.Error(), func(t *testing.T) {
			var calls atomic.Int32
			c := local(t, func(w http.ResponseWriter, r *http.Request) {
				switch calls.Add(1) {
				case 1:
					checkPoll(t, r, 0)
				case 2:
					checkPoll(t, r, 43)
				case 3:
					checkPoll(t, r, 45)
					fmt.Fprint(w, `{"ok":true,"result":[]}`)
					return
				default:
					t.Error("unexpected extra poll")
				}
				fmt.Fprint(w, batch) // include stale prefix on the second request
			})
			var seen []int64
			ingest := func(u telegram.Update) (store.Action, error) {
				if u.Message == nil {
					t.Fatal("ingested a non-message")
				}
				seen = append(seen, u.ID)
				if u.ID == 43 && len(seen) == 2 {
					return store.Action{}, failure
				}
				return store.Action{}, nil
			}
			ctx := bounded(t)
			if n, err := c.PollOnce(ctx, ingest); n != 2 || err != failure || !reflect.DeepEqual(seen, []int64{40, 43}) {
				t.Fatal(n, err, seen)
			}
			if n, err := c.PollOnce(ctx, ingest); n != 2 || err != nil || !reflect.DeepEqual(seen, []int64{40, 43, 43, 44}) {
				t.Fatal(n, err, seen)
			}
			if n, err := c.PollOnce(ctx, ingest); n != 0 || err != nil || calls.Load() != 3 {
				t.Fatal(n, err, calls.Load())
			}
		})
	}
}

func TestInvalidBatchNotConfirmed(t *testing.T) {
	for _, body := range []string{
		`{"ok":false,"result":[]}`,
		`{"ok":true,"result":null}`,
		`{"ok":true,"result":[{"message":{}}]}`,
		`{"ok":true,"result":[{"update_id":9,"message":null}]}`,
		`{"ok":true,"result":[{"update_id":9,"message":[]}]}`,
		`{"ok":true,"result":[{"update_id":9,"message":{}},{"update_id":7,"message":{}}]}`,
		`{"ok":true,"result":[{"update_id":9,"message":{}}]}{}`,
	} {
		c := local(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) })
		n, err := c.PollOnce(bounded(t), func(telegram.Update) (store.Action, error) {
			t.Error("unexpected ingest")
			return store.Action{}, nil
		})
		if err == nil || n != 0 || c.offset != 0 {
			t.Fatal(body, n, err, c.offset)
		}
	}
}
