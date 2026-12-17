package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"rolex/internal/backend/claude"
)

func accounts(args []string) int {
	home, e := os.UserHomeDir()
	if e != nil {
		return 1
	}
	root := filepath.Join(home, ".rolex")
	bin := filepath.Join(home, ".local/bin/claude")
	if len(args) == 2 && args[0] == "login" {
		if claude.Login(root, bin, args[1]) != nil {
			return 1
		}
		return 0
	}
	if len(args) != 1 || args[0] != "check" {
		return 2
	}
	_, ok, e := claude.PairStatus(context.Background(), root, bin)
	json.NewEncoder(os.Stdout).Encode(map[string]bool{claude.First: ok[0], claude.Second: ok[1], "distinct_ready": e == nil})
	if e != nil {
		return 1
	}
	return 0
}
