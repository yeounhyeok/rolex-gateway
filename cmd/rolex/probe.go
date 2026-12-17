package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"rolex/internal/tgwire"
	"strconv"
	"strings"
	"time"
)

// No token or destination in argv. The owner-only operator supplies an already
// reserved, authorized attempt over a pipe. No polling or automatic retries.
func probe() int {
	var p struct {
		Token      string
		Owner, Bot int64
		Confirm    string
	}
	st, err := os.Stdin.Stat()
	if err != nil || st.Mode()&os.ModeNamedPipe == 0 || json.NewDecoder(io.LimitReader(os.Stdin, 1024)).Decode(&p) != nil || p.Confirm != "owner-dm-once" || !strings.HasPrefix(p.Token, strconv.FormatInt(p.Bot, 10)+":") {
		return 2
	}
	c, err := tgwire.New(p.Token)
	if err != nil {
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	id, err := c.ProbeOwner(ctx, p.Owner, p.Bot)
	if err != nil {
		return 1
	}
	if json.NewEncoder(os.Stdout).Encode(map[string]any{"verified_private_dm": true, "message_id": id}) != nil {
		return 1
	}
	return 0
}
