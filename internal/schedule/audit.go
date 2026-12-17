// Package schedule audits a local Hermes snapshot. Hermes remains the sole
// scheduler: there is no registration, claiming, replay, execution or delivery.
package schedule

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Report contains counts only. State counts partition Total. Modes and readiness
// are for effectively enabled jobs only; Ready is NOT authorization to cut over.
// DuplicateIDs counts distinct repeated IDs across all states. MissingScripts
// counts missing, unsafe or non-regular references, including inactive jobs.
type Report struct {
	AuditOnly                                                       bool
	Total, Enabled, Paused, Completed, Disabled, Errored            int
	Monitor, NoAgent, Agent, InvalidModes                           int
	ScheduleReady, DeliveryReady, LocalOnly, Ready                  int
	DuplicateIDs, MissingIDs, MissingScripts, EnabledMissingScripts int
}

// Decode only the fields needed for the audit. Never return records or raw errors.
type job struct {
	ID            string
	Enabled       *bool
	State         string
	PausedAt      string `json:"paused_at"`
	MonitorScript string `json:"monitor_script"`
	MonitorURL    string `json:"monitor_url"`
	NoAgent       bool   `json:"no_agent"`
	Script        string
	Schedule      struct {
		Kind, Expr string
		Minutes    int
		RunAt      string `json:"run_at"`
	}
	NextRunAt string `json:"next_run_at"`
	Deliver   json.RawMessage
	Origin    struct {
		Platform string
		Chat     json.RawMessage `json:"chat_id"`
		Thread   json.RawMessage `json:"thread_id"`
	}
}

var invalidStore = errors.New("schedule: invalid cron/jobs.json")

// Audit reads only <absolute Hermes home>/cron/jobs.json and checks file
// metadata under scripts/. It never creates directories or repairs the store.
func Audit(home string) (Report, error) {
	if !filepath.IsAbs(home) {
		return Report{}, errors.New("schedule: absolute Hermes home required")
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return Report{}, errors.New("schedule: cannot open Hermes home")
	}
	defer root.Close()
	jobs, err := readJobs(root)
	if err != nil {
		return Report{}, err
	}
	// A missing scripts directory is a finding only for jobs needing files.
	var scripts *os.Root
	if info, err := root.Lstat("scripts"); err == nil && info.IsDir() {
		scripts, err = root.OpenRoot("scripts")
		if err == nil {
			defer scripts.Close()
		}
	}
	r := Report{AuditOnly: true, Total: len(jobs)}
	ids := make(map[string]int)
	for _, j := range jobs {
		if strings.TrimSpace(j.ID) == "" {
			r.MissingIDs++
			continue
		}
		ids[j.ID]++
		if ids[j.ID] == 2 {
			r.DuplicateIDs++
		}
	}
	for _, j := range jobs {
		missing := j.missingScripts(scripts, home)
		r.MissingScripts += missing
		switch {
		case j.State == "completed":
			r.Completed++
		case j.State == "error":
			r.Errored++
		case j.State == "paused" || j.PausedAt != "":
			r.Paused++
		case j.Enabled != nil && !*j.Enabled:
			r.Disabled++
		default: // Hermes defaults an omitted enabled flag to true.
			r.Enabled++
			r.EnabledMissingScripts += missing
			r.checkEnabled(j, ids[j.ID] == 1 && missing == 0)
		}
	}
	return r, nil
}

func readJobs(root *os.Root) ([]*job, error) {
	const path = "cron/jobs.json"
	const max = 32 << 20
	dir, err := root.Lstat("cron")
	if err != nil || !dir.IsDir() {
		return nil, errors.New("schedule: cannot open cron directory")
	}
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > max {
		return nil, invalidStore
	}
	f, err := root.Open(path)
	if err != nil {
		return nil, errors.New("schedule: cannot open cron/jobs.json")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || len(data) > max {
		return nil, invalidStore
	}
	var store struct{ Jobs []*job }
	data = bytes.TrimSpace(data)
	if bytes.HasPrefix(data, []byte("[")) {
		err = json.Unmarshal(data, &store.Jobs)
	} else {
		err = json.Unmarshal(data, &store)
	}
	if err != nil || store.Jobs == nil {
		return nil, invalidStore
	}
	for _, j := range store.Jobs {
		if j == nil {
			return nil, invalidStore
		}
	}
	return store.Jobs, nil
}

func (j *job) missingScripts(scripts *os.Root, home string) int {
	missing := 0
	if j.NoAgent && j.Script == "" {
		missing++
	}
	for _, name := range []string{j.Script, j.MonitorScript} {
		if name != "" && !scriptExists(scripts, home, name) {
			missing++
		}
	}
	return missing
}

func scriptExists(scripts *os.Root, home, name string) bool {
	if scripts == nil || strings.TrimSpace(name) == "" {
		return false
	}
	if strings.HasPrefix(name, "~/") {
		user, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		name = filepath.Join(user, name[2:])
	}
	if filepath.IsAbs(name) {
		rel, err := filepath.Rel(filepath.Join(home, "scripts"), name)
		if err != nil {
			return false
		}
		name = rel
	}
	if !filepath.IsLocal(name) {
		return false
	}
	// Root.Stat confines even intermediate symlinks to this profile's scripts.
	info, err := scripts.Stat(name)
	return err == nil && info.Mode().IsRegular()
}
