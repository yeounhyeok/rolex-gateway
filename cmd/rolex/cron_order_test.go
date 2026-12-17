package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"rolex/internal/backend"
	"rolex/internal/backend/claude"
	"slices"
	"testing"
	"time"
)

func TestCronOrder(t *testing.T) {
	root := t.TempDir()
	ids := [2]claude.Identity{{Name: claude.First}, {Name: claude.Second}}
	q := [2]backend.Load{{Peak: 12, Other: 5, Known: true}, {Peak: 12, Other: 10, Known: true}}
	for _, want := range [][]string{{claude.First, claude.Second}, {claude.Second}, {}} {
		if e := writeCronOrder(root, ids, q); e != nil {
			t.Fatal(e)
		}
		var order struct {
			Slots   []string
			Expires int64
		}
		raw, e := os.ReadFile(filepath.Join(root, "claude-order.json"))
		if e != nil || json.Unmarshal(raw, &order) != nil || !slices.Equal(order.Slots, want) || order.Expires <= time.Now().Unix() {
			t.Fatal(order, e)
		}
		if len(want) > 0 {
			q[2-len(want)].Peak = 100
		}
	}
}
