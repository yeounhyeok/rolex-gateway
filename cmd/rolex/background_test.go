package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"rolex/internal/store"
	"testing"
	"time"
)

func TestBackgroundStopUnit(t *testing.T) {
	if os.Getenv("ROLEX_UNIT_TEST") != "yes" {
		t.SkipNow()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	b := store.Background{Token: fmt.Sprintf("%x", rand.Text()[:16]), Age: 65}
	unit := "rolex-bg-" + b.Token + ".service"
	if err := exec.CommandContext(ctx, "systemd-run", "--user", "--collect", "--unit="+unit, "/bin/sleep", "30").Run(); err != nil {
		t.Fatal(err)
	}
	defer exec.Command("systemctl", "--user", "stop", unit).Run()
	if backgroundDone(ctx, b) {
		t.Fatal("active job reported as lost")
	}
	b.Cancelled = true
	for ctx.Err() == nil {
		if backgroundDone(ctx, b) {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("unit not stopped")
}
