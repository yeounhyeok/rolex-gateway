package tgwire

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
)

func TestOwnerOnlyStandalone(t *testing.T) {
	for _, id := range []int{42, 43} {
		var n atomic.Int32
		c := local(t, func(w http.ResponseWriter, r *http.Request) {
			n.Add(1)
			var b map[string]any
			if r.URL.Path != "/bot"+fakeToken+"/sendMessage" || json.NewDecoder(r.Body).Decode(&b) != nil || len(b) != 5 || b["chat_id"] != float64(42) || b["text"] != probeText || b["protect_content"] != true || b["disable_notification"] != false || b["allow_paid_broadcast"] != false {
				t.Error("bad payload")
			}
			fmt.Fprintf(w, `{"ok":true,"result":{"from":{"id":11,"is_bot":true},"chat":{"id":%d,"type":"private"},"message_id":20,"text":%q}}`, id, probeText)
		})
		ctx := bounded(t)
		if _, err := c.ProbeOwner(ctx, -20, 11); err == nil {
			t.Fatal("group")
		}
		mid, err := c.ProbeOwner(ctx, 42, 11)
		if n.Load() != 1 || (err == nil) != (id == 42) || (mid == 20) != (id == 42) {
			t.Fatal("bad receipt")
		}
	}
}
