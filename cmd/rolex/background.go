package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"rolex/internal/store"
	"strings"
	"time"
)

var bgToken = regexp.MustCompile("^[a-f0-9]{32}$")

// A failed D-Bus check is not proof that a process stopped.
func backgroundDone(ctx context.Context, b store.Background) bool {
	if !bgToken.MatchString(b.Token) {
		return false
	}
	if b.Finished {
		return true
	}
	if !b.Cancelled && b.Age < 60 {
		return false
	}
	unit := "rolex-bg-" + b.Token + ".service"
	sub, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	status, err := exec.CommandContext(sub, "systemctl", "--user", "show", "--property=ActiveState", "--value", unit).Output()
	if err != nil {
		return false
	}
	switch strings.TrimSpace(string(status)) {
	case "inactive", "failed":
		return true
	case "active", "activating", "reloading":
		if b.Cancelled {
			_ = exec.CommandContext(sub, "systemctl", "--user", "stop", "--no-block", unit).Run()
		}
	}
	return false
}
func watchBackground(ctx context.Context, db *store.Store) {
	tick := time.NewTicker(4 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			items, err := db.BackgroundTasks()
			if err != nil {
				fmt.Fprintln(os.Stderr, "background state unavailable")
				continue
			}
			for _, task := range items {
				if backgroundDone(ctx, task) && db.CloseBackground(task) != nil {
					fmt.Fprintf(os.Stderr, "background #%d completion pending\n", task.Seq)
				}
			}
		}
	}
}
