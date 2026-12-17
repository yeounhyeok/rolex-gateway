package schedule

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func (r *Report) checkEnabled(j *job, uniqueWithScripts bool) {
	monitor := j.MonitorScript != "" || j.MonitorURL != ""
	switch {
	case monitor:
		r.Monitor++
	case j.NoAgent:
		r.NoAgent++
	default: // An ordinary pre-run script does not replace the agent.
		r.Agent++
	}
	invalid := (monitor && j.NoAgent) || (j.NoAgent && strings.TrimSpace(j.Script) == "")
	if j.MonitorURL != "" {
		u, err := url.Parse(j.MonitorURL)
		invalid = invalid || j.MonitorScript != "" || err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http")
	}
	if invalid {
		r.InvalidModes++
	}
	scheduled := j.scheduleReady()
	if scheduled {
		r.ScheduleReady++
	}
	delivery, local := j.deliveryReady()
	if delivery {
		r.DeliveryReady++
	}
	if local {
		r.LocalOnly++
	}
	if scheduled && delivery && !invalid && uniqueWithScripts {
		r.Ready++
	}
}

// Validate the stored definition and next-run marker, not whether a job is due.
// Never compute a replacement timestamp, even if Hermes could repair the record.
func (j *job) scheduleReady() bool {
	if _, err := time.Parse(time.RFC3339Nano, j.NextRunAt); err != nil {
		return false
	}
	s := j.Schedule
	switch s.Kind {
	case "interval":
		return s.Minutes > 0
	case "once":
		_, err := time.Parse(time.RFC3339Nano, s.RunAt)
		return err == nil
	case "cron":
		fields := strings.Fields(s.Expr)
		if len(fields) != 5 {
			return false
		}
		for i, bounds := range [][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}} {
			if !cronField(fields[i], bounds[0], bounds[1]) {
				return false
			}
		}
		return true
	}
	return false
}

// Conservative numeric five-field subset: lists, ranges, wildcards and steps.
func cronField(field string, min, max int) bool {
	for _, part := range strings.Split(field, ",") {
		base, step, stepped := strings.Cut(part, "/")
		if stepped {
			n, err := strconv.ParseUint(step, 10, 32)
			if err != nil || n == 0 {
				return false
			}
		}
		if base == "*" {
			continue
		}
		first, last, span := strings.Cut(base, "-")
		lo, err := strconv.ParseUint(first, 10, 32)
		if err != nil || lo < uint64(min) || lo > uint64(max) {
			return false
		}
		if span {
			hi, err := strconv.ParseUint(last, 10, 32)
			if err != nil || hi < lo || hi > uint64(max) {
				return false
			}
		}
	}
	return true
}

// DeliveryReady means all destinations are structurally present in the snapshot,
// not that a bot is connected or authorized. Local output needs no destination.
// Do not consult live adapters, environment credentials or home-channel settings.
func (j *job) deliveryReady() (ready, localOnly bool) {
	var value string
	if len(j.Deliver) > 0 && json.Unmarshal(j.Deliver, &value) != nil {
		var list []string
		if json.Unmarshal(j.Deliver, &list) != nil {
			return false, false
		}
		value = strings.Join(list, ",")
	}
	if value == "" {
		return true, true
	}
	localOnly = true
	for _, token := range strings.Split(value, ",") {
		token = strings.TrimSpace(token)
		if token == "local" {
			continue
		}
		localOnly = false
		if token == "origin" || token == j.Origin.Platform {
			if !targetReady(j.Origin.Platform, scalar(j.Origin.Chat), scalar(j.Origin.Thread)) {
				return false, false
			}
			continue
		}
		platform, chat, explicit := strings.Cut(token, ":")
		if !explicit {
			return false, false
		}
		var thread string
		if platform == "telegram" {
			chat, thread, explicit = strings.Cut(chat, ":")
			if explicit && thread == "" {
				return false, false
			}
		}
		if !targetReady(platform, chat, thread) {
			return false, false
		}
	}
	return true, localOnly
}

func scalar(raw json.RawMessage) string {
	var s string
	if len(raw) == 0 || json.Unmarshal(raw, &s) == nil {
		return s
	}
	if _, err := strconv.ParseInt(string(raw), 10, 64); err == nil {
		return string(raw)
	}
	return ""
}

func targetReady(platform, chat, thread string) bool {
	if strings.TrimSpace(platform) == "" || strings.TrimSpace(chat) == "" {
		return false
	}
	if platform != "telegram" {
		return true
	}
	id, err := strconv.ParseInt(chat, 10, 64)
	if err != nil || id == 0 || strconv.FormatInt(id, 10) != chat {
		return false
	}
	if thread == "" {
		return true
	}
	topic, err := strconv.ParseInt(thread, 10, 64)
	return err == nil && topic > 0 && strconv.FormatInt(topic, 10) == thread
}
