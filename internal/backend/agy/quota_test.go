package agy

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUsageChecksLoginWithoutSendingTurns(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{Dir: dir, Home: dir, Identity: identity(dir), Binary: filepath.Join(dir, "agy")}
	if err := os.WriteFile(cfg.Binary, []byte("#!/bin/sh\necho \"$*\" >> calls\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	a, b := cfg.Quota(context.Background())
	log, _ := os.ReadFile(filepath.Join(dir, "calls"))
	if string(log) != "usage --json\nlogin --status\n" || a.Notice == "" || a.Notice != b.Notice {
		t.Fatal(string(log), a, b)
	}
}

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
