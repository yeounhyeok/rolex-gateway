package agy

import (
	"testing"
	"time"
)

func TestQuotaBuckets(t *testing.T) {
	const raw = `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
 {"buckets":[{"id":"3p-weekly","window":"weekly","remaining_fraction":1},{"id":"3p-5h","window":"5h","remaining_fraction":0}]},
 {"buckets":[{"id":"gemini-5h","window":"5h","remaining_fraction":0.625,"reset_time":"2027-01-01T09:00:00Z"},{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.25}]}]}}}`
	a, b := parseQuota([]byte(raw), time.Unix(100, 0))
	if a.FiveHour.Remaining != 62.5 || a.Week.Remaining != 25 || b.Week.Remaining != 100 || !b.FiveHour.Known || !b.FiveHour.Reset.IsZero() || b.FiveHour.Remaining != 0 {
		t.Fatal(a, b)
	}
	future, _ := time.Parse(time.RFC3339, "2027-01-02T09:00:00Z")
	a, _ = parseQuota([]byte(raw), future)
	if a.FiveHour.Known || !a.Week.Known {
		t.Fatal(a)
	}
	a, b = parseQuota([]byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"buckets":[{"id":"gemini-5h","window":"5h"},{"id":"3p-weekly","window":"weekly","remaining_fraction":9}]}]}}}`), future)
	if a.FiveHour.Known || b.Week.Known {
		t.Fatal("unverified quota")
	}
}
