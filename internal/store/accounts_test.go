package store

import (
	"fmt"
	"rolex/internal/backend"
	"strings"
	"testing"
)

func TestSubscriptionRotation(t *testing.T) {
	for _, known := range []bool{false, true} {
		t.Run(fmt.Sprint(known), func(t *testing.T) {
			db, scope, policy := chatDB(t)
			load := backend.Load{Known: known, Peak: 45, Other: 11}
			pair := [2]Candidate{{"A", "one", load}, {"B", "two", load}}
			for j, want := range []string{"A", "A", "A", "B", "B", "B", "A"} {
				id := int64(j + 1)
				v := chatTurn(t, db, scope, policy, id, fmt.Sprintf("question-%d", id))
				v.Backend = "claude"
				ensure(t, db.Pin(&v, pair))
				if v.Slot != want || v.Resume != (j != 0 && j != 3) {
					t.Fatalf("turn %d: wanted %s, got %s resume=%t", id, want, v.Slot, v.Resume)
				}
				h, e := db.Handoff(v)
				ensure(t, e)
				if j == 3 || j == 6 {
					if !strings.Contains(h, fmt.Sprintf("question-%d", id-1)) {
						t.Fatal("missing preceding exchange")
					}
				} else if h != "" {
					t.Fatal("replayed stale handoff")
				}
				ensure(t, db.Finish(v, "answer", nil, true))
				d, e := db.TakeDelivery()
				ensure(t, e)
				ensure(t, db.CompleteDelivery(d, id+400, false))
			}
			counts, last, e := db.SubscriptionCounts(scope, [2]string{"A", "B"})
			ensure(t, e)
			if counts != [2]int{4, 3} || last != "A" {
				t.Fatal(counts, last)
			}
			scope.Thread++
			counts, last, e = db.SubscriptionCounts(scope, [2]string{"A", "B"})
			ensure(t, e)
			if counts != [2]int{} || last != "" {
				t.Fatal("cross-topic counts")
			}
		})
	}
}
func TestQuotaGapAndAvailability(t *testing.T) {
	load := func(p, q float64) backend.Load { return backend.Load{Peak: p, Other: q, Known: true} }
	for _, c := range []struct {
		a, b   backend.Load
		streak int
		want   bool
	}{
		{load(50, 20), load(47, 10), 1, true},
		{load(50, 20), load(50, 16), 1, true},
		{load(50, 20), load(52, 18), 1, false},
		{load(50, 20), load(52, 18), 3, true},
		{load(20, 10), load(80, 50), 4, false},
		{load(100, 20), load(20, 10), 0, true},
		{load(100, 20), load(100, 10), 5, false},
		{load(95, 20), load(96, 10), 4, false},
		{backend.Load{}, load(99, 40), 4, false},
		{load(99, 40), backend.Load{}, 1, true},
		{backend.Load{Unavailable: true}, load(10, 5), 1, true},
		{load(98, 35), backend.Load{Unavailable: true}, 6, false},
	} {
		if switchLogin(c.a, c.b, c.streak) != c.want {
			t.Fatal(c)
		}
	}
}
