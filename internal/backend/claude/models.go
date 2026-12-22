package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Catalog is one verified subscription's model metadata. Never infer
// subscription access from the separately billed /v1/models endpoint.
type Catalog struct {
	Models  []string
	Aliases map[string]string
	Efforts map[string][]string
}

// Models returns independent results so one failed login cannot erase the
// other account's list. The caller keeps the last good data for empty slots.
func (p Pair) Models(ctx context.Context) (out [2]Catalog) {
	if !p.Valid() {
		return out
	}
	var wg sync.WaitGroup
	for i, id := range p.IDs {
		wg.Go(func() {
			c := p.profiles[i]
			root := filepath.Dir(filepath.Dir(c.Home))
			if cfg, err := Native(root, c.Binary, id.Name, false); err != nil || cfg != c {
				return
			}
			lock, err := c.lease(syscall.LOCK_SH)
			if err != nil {
				return
			}
			defer lock.Close()
			s, err := c.probe(ctx)
			if err != nil {
				return
			}
			if fingerprint, err := s.identity(c.Home); err != nil || fingerprint != id.Fingerprint {
				return
			}
			out[i] = c.models(ctx)
		})
	}
	wg.Wait()
	return out
}

// This is the SDK initialize handshake alone. No user message, session
// persistence, tool access, model turn or credentials in the arguments.
func (c Config) models(ctx context.Context) Catalog {
	cmd := exec.CommandContext(ctx, c.Binary, "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--tools", "", "--strict-mcp-config", "--disable-slash-commands", "--no-session-persistence", "--setting-sources", "", "--system-prompt", "")
	cmd.Dir, cmd.Env, cmd.WaitDelay = c.Dir, c.env(), time.Second
	cmd.Stdin = strings.NewReader(`{"type":"control_request","request_id":"rolex-models","request":{"subtype":"initialize"}}` + "\n")
	data, err := cmd.Output()
	if err != nil || len(data) > 2<<20 {
		return Catalog{}
	}
	return decodeModels(bytes.NewReader(data))
}

func decodeModels(r io.Reader) Catalog {
	dec := json.NewDecoder(r)
	for {
		var msg struct {
			Type     string
			Response struct {
				RequestID string `json:"request_id"`
				Subtype   string
				Response  struct {
					Models []struct {
						Value, ResolvedModel  string
						SupportsEffort        *bool
						SupportedEffortLevels []string
					}
				}
			}
		}
		if dec.Decode(&msg) != nil {
			return Catalog{}
		}
		if msg.Type != "control_response" || msg.Response.RequestID != "rolex-models" {
			continue
		}
		if msg.Response.Subtype != "success" {
			return Catalog{}
		}
		c := Catalog{Aliases: make(map[string]string), Efforts: make(map[string][]string)}
		for _, row := range msg.Response.Response.Models {
			id := row.ResolvedModel
			if id == "" {
				id = row.Value
			}
			if !apiModelPattern.MatchString(id) {
				continue
			}
			if !slices.Contains(c.Models, id) {
				c.Models = append(c.Models, id)
			}
			switch row.Value {
			case "sonnet", "opus", "haiku", "fable":
				if strings.HasPrefix(id, "claude-"+row.Value+"-") {
					c.Aliases[row.Value] = id
				}
			}
			if row.SupportsEffort != nil && !*row.SupportsEffort {
				c.Efforts[id] = nil
			} else if len(row.SupportedEffortLevels) > 0 {
				var levels []string
				for _, e := range row.SupportedEffortLevels {
					switch e {
					case "low", "medium", "high", "xhigh", "max":
						if !slices.Contains(levels, e) {
							levels = append(levels, e)
						}
					}
				}
				c.Efforts[id] = levels
			}
		}
		return c
	}
}
