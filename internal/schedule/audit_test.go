package schedule

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Tests use temporary, synthetic homes only. No environment lookup for jobs.
func fixture(t *testing.T, data string) string {
	t.Helper()
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, "cron"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "cron", "jobs.json"), []byte(data), 0400); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestAuditReadOnly(t *testing.T) {
	const data = `{"updated_at":"ignored", "jobs":[
		{"id":"m","enabled":true,"state":"scheduled","monitor_script":"check.sh","schedule":{"kind":"interval","minutes":15},"next_run_at":"2030-01-01T00:00:00+09:00","deliver":"origin","origin":{"platform":"telegram","chat_id":"-100","thread_id":"9"}},
		{"id":"u","monitor_url":"https://example.invalid/private","schedule":{"kind":"once","run_at":"2030-01-01T00:00:00Z"},"next_run_at":"2030-01-01T00:00:00Z","deliver":"local"},
		{"id":"n","no_agent":true,"script":"check.sh","schedule":{"kind":"cron","expr":"*/5 0,12 * * 1-5"},"next_run_at":"2030-01-01T00:00:00.345Z","deliver":"telegram:-100:9"},
		{"id":"a","script":"check.sh","prompt":"private","monitor_state":{},"schedule":{"kind":"interval","minutes":2},"next_run_at":"2030-01-01T00:00:00Z","deliver":["origin","telegram:22"],"origin":{"platform":"telegram","chat_id":22}},
		{"id":"p","enabled":false,"state":"paused","monitor_script":"absent"},
		{"id":"h","enabled":true,"paused_at":"set"},
		{"id":"c","enabled":false,"state":"completed"},
		{"id":"d","enabled":false},
		{"id":"e","state":"error"}
	]}`
	home := fixture(t, data)
	dir := filepath.Join(home, "scripts")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(home, "ran")
	if err := os.WriteFile(filepath.Join(dir, "check.sh"), []byte(fmt.Sprintf("#!/bin/sh\n: > %q\n", marker)), 0700); err != nil {
		t.Fatal(err)
	}
	want := Report{AuditOnly: true, Total: 9, Enabled: 4, Paused: 2, Completed: 1, Disabled: 1, Errored: 1,
		Monitor: 2, NoAgent: 1, Agent: 1, ScheduleReady: 4, DeliveryReady: 4, LocalOnly: 1, Ready: 4, MissingScripts: 1}
	for i := 0; i < 2; i++ {
		got, err := Audit(home)
		if err != nil || got != want {
			t.Fatalf("audit: %+v, %v; want %+v", got, err, want)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("script execution marker present")
	}
	b, err := os.ReadFile(filepath.Join(home, "cron", "jobs.json"))
	entries, listErr := os.ReadDir(filepath.Join(home, "cron"))
	if err != nil || string(b) != data || listErr != nil || len(entries) != 1 {
		t.Fatal("audit modified store or left artifacts")
	}
}

func TestIdentityAndModeBlockers(t *testing.T) {
	home := fixture(t, `[
		{"id":"dup","schedule":{"kind":"interval","minutes":2},"next_run_at":"2030-01-01T00:00:00Z"},
		{"id":"dup","state":"paused"}, {"id":"dup","state":"completed"},
		{"id":" ","schedule":{"kind":"interval","minutes":2},"next_run_at":"2030-01-01T00:00:00Z"},
		{"id":"n","no_agent":true},
		{"id":"m","no_agent":true,"script":"missing","monitor_url":"https://example.invalid"},
		{"id":"b","monitor_script":"missing","monitor_url":"https://example.invalid"}
	]`)
	got, err := Audit(home)
	want := Report{AuditOnly: true, Total: 7, Enabled: 5, Paused: 1, Completed: 1, DuplicateIDs: 1, MissingIDs: 1,
		Agent: 2, Monitor: 2, NoAgent: 1, InvalidModes: 3, MissingScripts: 3, EnabledMissingScripts: 3,
		ScheduleReady: 2, DeliveryReady: 5, LocalOnly: 5}
	if err != nil || got != want {
		t.Fatalf("audit: %+v, %v; want %+v", got, err, want)
	}
	if _, err := os.Stat(filepath.Join(home, "scripts")); !os.IsNotExist(err) {
		t.Fatal("created scripts directory")
	}
}

func TestScriptConfinement(t *testing.T) {
	home := fixture(t, `{"jobs":[{"id":"a","script":"../cron/jobs.json"},{"id":"b","monitor_script":"escape"},{"id":"c","script":"."}]}`)
	dir := filepath.Join(home, "scripts")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../cron/jobs.json", filepath.Join(dir, "escape")); err != nil {
		t.Fatal(err)
	}
	got, err := Audit(home)
	if err != nil || got.EnabledMissingScripts != 3 {
		t.Fatalf("unsafe files: %+v, %v", got, err)
	}
	file := filepath.Join(dir, "ok.py")
	if err := os.WriteFile(file, nil, 0400); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if !scriptExists(root, home, file) || scriptExists(root, home, filepath.Join(home, "cron", "jobs.json")) {
		t.Fatal("absolute path confinement")
	}
}

func TestReadinessGaps(t *testing.T) {
	for i, data := range []string{
		`{"schedule":{"kind":"interval","minutes":0},"next_run_at":"2030-01-01T00:00:00Z","deliver":"origin"}`,
		`{"schedule":{"kind":"interval","minutes":1},"deliver":"telegram"}`,
		`{"schedule":{"kind":"once","run_at":"bad"},"next_run_at":"2030-01-01T00:00:00Z","deliver":"telegram:-1:0"}`,
		`{"schedule":{"kind":"cron","expr":"61 * * * *"},"next_run_at":"2030-01-01T00:00:00Z","deliver":"local,origin","origin":{"platform":"telegram"}}`,
		`{"schedule":{"kind":"cron","expr":"*/0 * * * *"},"next_run_at":"2030-01-01T00:00:00Z","deliver":"telegram:"}`,
		`{"schedule":{"kind":"unknown"},"next_run_at":"bad","deliver":{}}`,
	} {
		var j job
		if err := json.Unmarshal([]byte(data), &j); err != nil {
			t.Fatal(err)
		}
		if ready, local := j.deliveryReady(); ready || local || j.scheduleReady() {
			t.Errorf("case %d: false readiness", i)
		}
	}
}

func TestBadStore(t *testing.T) {
	for _, data := range []string{"", `{}`, `null`, `{"jobs":null}`, `{"jobs":[null]}`, `{"jobs":[{"enabled":"private"}]}`, `{"jobs":[]}private`} {
		got, err := Audit(fixture(t, data))
		if err == nil || got != (Report{}) || strings.Contains(err.Error(), "private") {
			t.Fatal("expected sanitized error without partial report")
		}
	}
	if got, err := Audit(fixture(t, `{"jobs":[]}`)); err != nil || got != (Report{AuditOnly: true}) {
		t.Fatal("valid empty store rejected")
	}
	if _, err := Audit(t.TempDir()); err == nil {
		t.Fatal("missing store accepted")
	}
	if _, err := Audit("."); err == nil {
		t.Fatal("relative home accepted")
	}
}
