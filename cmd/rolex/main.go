package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"rolex/internal/legacy"
	"rolex/internal/schedule"
	"rolex/internal/telegram"
	"time"
)

func historyCheck(home, file, bot string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	st, e := os.Lstat(file)
	if e != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
		return false
	}
	data, e := os.ReadFile(file)
	var m telegram.Manifest
	return e == nil && json.Unmarshal(data, &m) == nil && bot != "" && bot == m.Bot && legacy.CheckDM(ctx, home, file, m)
}
func main() {
	if len(os.Args) == 2 && (os.Args[1] == "direct" || os.Args[1] == "preflight") {
		if relay() != nil {
			fmt.Fprintln(os.Stderr, "direct stopped: check policy, identity, transport and lock")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "test-front" || os.Args[1] == "test-worker") {
		if runTestService(os.Args[1]) != nil {
			fmt.Fprintln(os.Stderr, "test service stopped: check private dedicated-bot configuration, ownership and worker")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 5 && os.Args[1] == "history-check" {
		if !historyCheck(os.Args[2], os.Args[3], os.Args[4]) {
			fmt.Fprintln(os.Stderr, "DM metadata mismatch")
			os.Exit(1)
		}
		fmt.Println(`{"dm_route_metadata":true,"message_bodies_read":false,"access_granted":false}`)
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "local-check" {
		if localCheck() != nil {
			fmt.Fprintln(os.Stderr, "local check failed")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "probe-owner-dm" {
		os.Exit(probe())
	}
	if len(os.Args) == 2 && (os.Args[1] == "rehearse" || os.Args[1] == "_offline_front") {
		run := rehearse
		if os.Args[1] == "_offline_front" {
			run = testFront
		}
		if run() != nil {
			fmt.Fprintln(os.Stderr, "rehearsal failed")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "schedule-audit" {
		r, e := schedule.Audit(os.Args[2])
		if e != nil {
			fmt.Fprintln(os.Stderr, "schedule audit failed")
			os.Exit(1)
		}
		if json.NewEncoder(os.Stdout).Encode(r) != nil || r.Ready != r.Enabled || r.MissingIDs+r.DuplicateIDs+r.MissingScripts+r.Errored > 0 {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "accounts" {
		os.Exit(accounts(os.Args[2:]))
	}
	if len(os.Args) == 4 && os.Args[1] == "context-check" {
		if contextCheck(os.Args[2], os.Args[3]) != nil {
			fmt.Fprintln(os.Stderr, "local context check failed")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "selftest" {
		if e := selftest(); e != nil {
			fmt.Fprintln(os.Stderr, "offline check failed:", e)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "-p" {
		if e := fixture(os.Args[1:]); e != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) != 5 || os.Args[1] != "audit" {
		fmt.Fprintln(os.Stderr, "usage: rolex test-worker | rolex test-front | rolex history-check HISTORY_HOME MANIFEST BOT_USERNAME | rolex local-check | rolex rehearse | rolex schedule-audit HERMES_HOME | rolex accounts check | rolex accounts login Claude-1-new|Claude-2-new | rolex selftest | rolex context-check HERMES_HOME RELATIVE_PROMPT | rolex audit HERMES_HOME MANIFEST BOT_USERNAME")
		os.Exit(2)
	}
	root, e := filepath.Abs(os.Args[2])
	if e != nil {
		os.Exit(2)
	}
	r, e := telegram.Audit(root, os.Args[3], os.Args[4])
	if e != nil {
		fmt.Fprintln(os.Stderr, "audit failed:", e)
		os.Exit(1)
	}
	json.NewEncoder(os.Stdout).Encode(r)
}
