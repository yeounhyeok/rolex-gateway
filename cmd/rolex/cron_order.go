package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"rolex/internal/backend"
	"rolex/internal/backend/claude"
	"time"
)

// The scheduled runner needs only the order, not OAuth credentials or usage.
func writeCronOrder(root string, ids [2]claude.Identity, loads [2]backend.Load) error {
	order := [2]int{1, 0}
	if loads[0].PreferTo(loads[1]) {
		order = [2]int{0, 1}
	}
	slots := []string{}
	for _, i := range order {
		if !loads[i].Exhausted() {
			slots = append(slots, ids[i].Name)
		}
	}
	f, err := os.CreateTemp(root, ".claude-order-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	rotate := len(slots) == 2 && !loads[0].PreferTo(loads[1]) && !loads[1].PreferTo(loads[0])
	err = json.NewEncoder(f).Encode(map[string]any{"slots": slots, "rotate": rotate, "expires": time.Now().Add(150 * time.Second).Unix()})
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(root, "claude-order.json"))
}
