package store

import (
	"fmt"
	"rolex/internal/telegram"
	"strings"
	"testing"
	"time"
)

func TestObservedTopic(t *testing.T) {
	db, e := Open(t.TempDir() + "/db")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	add := func(chat, thread, id, reply int64, txt string) {
		if e := db.Observe(chat, thread, id, time.Now().Unix(), reply, "peer", txt); e != nil {
			t.Fatal(e)
		}
	}
	add(-10, 3, 1, 0, "oldtarget")
	add(-10, 3, 2, 0, "oldkeyword")
	for mid := int64(3); mid < 28; mid++ {
		add(-10, 3, mid, 0, fmt.Sprint(mid))
	}
	add(-10, 3, 28, 0, "stale")
	add(-10, 3, 28, 0, "updated")
	add(-10, 3, 29, 0, "password = hidden123")
	add(-10, 3, 30, 1, "current")
	add(-10, 3, 31, 0, "future")
	add(-11, 3, 12, 0, "foreign")
	add(-10, 7, 3, 0, "other")
	turn := Turn{Scope: telegram.Scope{Chat: -10, Kind: "topic", Thread: 3, Access: "research-owner"}, Source: 30}
	s, e := db.TopicContext(&turn, []string{"oldkeyword"}, false)
	if e != nil {
		t.Fatal(e)
	}
	for _, w := range []string{"oldtarget", "oldkeyword", "updated"} {
		if !strings.Contains(s, w) {
			t.Fatal(w)
		}
	}
	for _, w := range []string{"stale", "current", "future", "foreign", "other", "hidden123"} {
		if strings.Contains(s, w) {
			t.Fatal(w)
		}
	}
	var n int
	if err := db.db.QueryRow("select count(*) from inbox").Scan(&n); err != nil || n != 0 {
		t.Fatal("passive message became a request")
	}
}
