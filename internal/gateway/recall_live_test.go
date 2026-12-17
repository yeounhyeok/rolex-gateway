//go:build nativecheck

package gateway

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// Requires an explicit local approval per run. Do not build into the gateway.
func TestColdPairLive(t *testing.T) {
	if os.Getenv("ROLEX_AUTHORIZED_CHECK") != "subscription-four-turns" {
		t.Skip("not authorized")
	}
	h, e := os.UserHomeDir()
	must(t, e)
	root := filepath.Join(h, ".rolex")
	lock, e := os.OpenFile(filepath.Join(root, "gateway.lock"), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	must(t, e)
	defer lock.Close()
	must(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	checkColdPair(t, root, filepath.Join(h, ".local/bin/claude"), "haiku")
}
