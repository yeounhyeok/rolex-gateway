package codex

import (
	"encoding/json"
	"testing"
	"time"
)

func TestQuotaWindows(t *testing.T) {
	now := time.Unix(500, 0)
	var l accountLimits
	if err := json.Unmarshal([]byte(`{"limitId":"codex","primary":{"usedPercent":74,"windowDurationMins":10080,"resetsAt":2000},"secondary":{"usedPercent":100,"windowDurationMins":300,"resetsAt":600}}`), &l); err != nil {
		t.Fatal(err)
	}
	q := l.windows(now)
	if !q.FiveHour.Valid(now) || q.FiveHour.Remaining != 0 || q.Week.Remaining != 26 || q.FiveHour.Valid(time.Unix(600, 0)) {
		t.Fatal(q)
	}
	bad := 101.0
	l.Primary.UsedPercent = &bad
	l.Secondary.UsedPercent = nil
	if q = l.windows(now); q.Week.Known || q.FiveHour.Known {
		t.Fatal(q)
	}
}
