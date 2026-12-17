package codex

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"

	"rolex/internal/backend"
)

// model/list identifies selectable models but omits their window sizes. Read
// the catalog maintained by the same CLI that will start or resume the thread.
type modelWindow struct {
	Model     string `json:"slug"`
	Default   int64  `json:"context_window"`
	Maximum   int64  `json:"max_context_window"`
	Effective int64  `json:"effective_context_window_percent"`
}

func (m modelWindow) usable(override int64) int64 {
	n := m.Default
	if override > 0 {
		n = override
	}
	if m.Maximum > 0 {
		n = min(n, m.Maximum)
	}
	if n <= 0 || n > 1<<53 || m.Effective <= 0 || m.Effective > 100 {
		return 0
	}
	return n * m.Effective / 100
}

func (c *client) windows(cfg Config) map[string]int64 {
	var settings struct {
		Config struct {
			Window int64 `json:"model_context_window"`
		}
	}
	if c.call("config/read", obj{"includeLayers": false, "cwd": cfg.Dir}, &settings) != nil {
		return nil
	}
	f, err := os.Open(filepath.Join(cfg.Home, ".codex", "models_cache.json"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var catalog struct{ Models []modelWindow }
	if json.NewDecoder(io.LimitReader(f, 16<<20)).Decode(&catalog) != nil {
		return nil
	}
	windows := make(map[string]int64)
	for _, m := range catalog.Models {
		windows[m.Model] = m.usable(settings.Config.Window)
	}
	return windows
}

func compactLimit(usable int64) int64 {
	return usable * backend.CompactPercent / 100
}
