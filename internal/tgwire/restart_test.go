package tgwire

import (
	"database/sql"
	"fmt"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"

	"rolex/internal/gateway"
	"rolex/internal/store"
	"rolex/internal/telegram"
)

// Replay the same unconfirmed update after closing both engine and store.
// /stop creates its outbox entry in Accept, with no model or worker involved.
func TestRestart(t *testing.T) {
	const update = `{"ok":true,"result":[{"update_id":51,"message":{
		"message_id":101,"from":{"id":42},"chat":{"id":-20,"type":"supergroup","is_forum":true},
		"is_topic_message":true,"message_thread_id":7,"text":"/stop"}}]}`
	policy := func() telegram.Policy {
		return telegram.Policy{Bot: "test_bot", BotID: 11, Chats: map[int64]telegram.Rule{
			-20: {Profile: "test", Workspace: "w", Access: "chat", Members: true, Admins: map[int64]bool{42: true}},
		}}
	}
	for _, state := range []string{"sent", "unknown"} {
		t.Run(state, func(t *testing.T) {
			ctx := bounded(t)
			dir := filepath.Join(t.TempDir(), "state")
			var sends, polls atomic.Int32
			handler := func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/bot" + fakeToken + "/getUpdates":
					if polls.Add(1) == 3 {
						checkPoll(t, r, 52)
						fmt.Fprint(w, `{"ok":true,"result":[]}`)
						return
					}
					checkPoll(t, r, 0)
					fmt.Fprint(w, update)
				case "/bot" + fakeToken + "/sendMessage":
					sends.Add(1)
					if state == "unknown" {
						panic(http.ErrAbortHandler) // request arrived, response lost
					}
					fmt.Fprint(w, `{"ok":true,"result":{"message_id":201,"chat":{"id":-20},"message_thread_id":7}}`)
				default:
					t.Error("unexpected endpoint")
				}
			}
			run := func(restart bool) {
				db, err := store.Open(dir)
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				g := gateway.New(db, policy, nil)
				defer g.Close()
				c := local(t, handler)
				n, err := c.PollOnce(ctx, func(u telegram.Update) (store.Action, error) {
					a, err := g.Ingest(u)
					if a.Duplicate != restart {
						t.Fatalf("duplicate=%v after restart=%v", a.Duplicate, restart)
					}
					return a, err
				})
				if n != 1 || err != nil {
					t.Fatal(n, err)
				}
				if !restart {
					err = g.Deliver(ctx, c.Send)
					if (err == nil) != (state == "sent") {
						t.Fatalf("delivery: %v", err)
					}
				} else if n, err = c.PollOnce(ctx, g.Ingest); n != 0 || err != nil {
					t.Fatal(n, err)
				}
				if err = g.Deliver(ctx, c.Send); err != sql.ErrNoRows {
					t.Fatalf("delivery replayed: %v", err)
				}
			}
			run(false)
			run(true)
			if sends.Load() != 1 || polls.Load() != 3 {
				t.Fatal(sends.Load(), polls.Load())
			}
			// Confirm the persisted state and that an uncertain send has no binding.
			db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "rolex.db")+"?mode=ro")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var got string
			var id sql.NullInt64
			err = db.QueryRowContext(ctx, `SELECT state,sent_id FROM outbox`).Scan(&got, &id)
			if err != nil || got != state || id.Valid != (state == "sent") || id.Valid && id.Int64 != 201 {
				t.Fatal(err, got, id)
			}
		})
	}
}
