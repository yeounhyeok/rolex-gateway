package agy

import "strings"

// The stream-json result in agy 1.6.x omits the capacity. These exact IDs
// were checked via statusLine.context_window.context_window_size on 2026-12-19.
// This is the raw window, before AGY_CLI_AUTO_COMPACT_OVERRIDE is applied.
// Leave new model IDs unmetered until the CLI reports a verified capacity.
func contextWindow(id string) int64 {
	switch id {
	case "gemini-4-neon-low", "gemini-4-neon-medium", "gemini-4-neon-high", "gemini-4-neon-xhigh",
		"gemini-4-carbon-low", "gemini-4-carbon-medium", "gemini-4-carbon-high",
		"gemini-4-hydrogen-low", "gemini-4-hydrogen-medium", "gemini-4-hydrogen-high", "gemini-4-hydrogen-xhigh",
		"gemini-helium-low", "gemini-helium-medium", "gemini-helium-high", "gemini-helium-xhigh",
		"gemini-pro-orchestrator", "gemini-pro-orchestrator-neon":
		return 1048576
	case "claude-opus-5-5-low", "claude-opus-5-5-medium", "claude-opus-5-5-high",
		"claude-sonnet-5-5-low", "claude-sonnet-5-5-medium", "claude-sonnet-5-5-high":
		return 1000000
	}
	return 0
}

// agy selects effort through a distinct model ID. A stale route option
// (including one saved under a Claude-looking ID) cannot override that ID.
func SplitEffort(id string) (string, string) {
	if i := strings.LastIndexByte(id, '-'); i >= 0 {
		switch id[i+1:] {
		case "none", "low", "medium", "high", "xhigh", "max":
			return id[:i], id[i+1:]
		}
	}
	return id, ""
}
