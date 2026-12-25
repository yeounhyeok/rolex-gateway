package gateway

import (
	"rolex/internal/backend/agy"
	"rolex/internal/backend/claude"
	"rolex/internal/backend/codex"
	"rolex/internal/store"
	"slices"
	"strconv"
	"strings"
)

// All slices and maps are immutable after publication. g.mu protects a
// short copy at claim time; an active turn never reads the next generation.
type modelCatalog struct {
	subscriptions [2]claude.Catalog
	codex         codex.Config
	agy           agy.Config
	api           claude.API
	previous      string
}

// UpdateModels runs after the probes, never holding the intake mutex for I/O.
// A failure in one slot leaves only its own last successful list in place.
func (g *Engine) UpdateModels(sub [2]claude.Catalog, c codex.Config, a agy.Config, api claude.API) {
	blocked := a.Home != "" && agy.Blocked(a.Home)
	g.mu.Lock()
	defer g.mu.Unlock()
	var previous []string
	for i, v := range sub {
		if len(v.Models) > 0 {
			g.subscriptions[i] = v
		} else if len(g.subscriptions[i].Models) > 0 && len(previous) == 0 {
			previous = append(previous, "Claude")
		}
	}
	if len(c.Models) > 0 && c.Identity != "" && (g.codex.Identity == "" || g.codex.Identity == c.Identity) && slices.Contains(c.Models, c.Default) {
		if g.codex.Identity == "" {
			g.codex = c
		} else {
			// Keep the shared authentication refresh gate for this login.
			g.codex.Models, g.codex.Efforts, g.codex.Default = c.Models, c.Efforts, c.Default
			g.codex.DisplayNames = c.DisplayNames
			g.codex.AudioModels = c.AudioModels
		}
	} else if len(g.codex.Models) > 0 {
		previous = append(previous, "Codex")
	}
	if blocked {
		g.agy = agy.Config{}
	} else if len(a.Models) > 0 && a.Identity != "" && (g.agy.Identity == "" || g.agy.Identity == a.Identity) && slices.Contains(a.Models, a.Default) {
		g.agy = a
	} else if len(g.agy.Models) > 0 {
		previous = append(previous, "Antigravity")
	}
	if len(api.Models) > 0 {
		g.api = api
	} else if len(g.api.Models) > 0 {
		previous = append(previous, "Anthropic API")
	}
	g.previous = strings.Join(previous, " · ")
}

func (g *Engine) turnModels(t store.Turn) modelCatalog {
	g.mu.Lock()
	defer g.mu.Unlock()
	if active, ok := g.active[lane{t.Scope, t.Job}]; ok && active.seq == t.Seq {
		return active.models
	}
	return g.modelCatalog
}

// Resolve a text shortcut only against the subscription that reported it.
// For staggered rollouts compare numeric versions of that same alias only.
func newerClaude(a, b string) bool {
	x, y := claudeVersion.FindStringSubmatch(a), claudeVersion.FindStringSubmatch(b)
	if x == nil || y == nil || x[1] != y[1] {
		return false
	}
	for i := 2; i <= 4; i++ {
		n, _ := strconv.Atoi(strings.TrimPrefix(x[i], "-"))
		m, _ := strconv.Atoi(strings.TrimPrefix(y[i], "-"))
		if n != m {
			return n > m
		}
	}
	return false
}

func (c modelCatalog) resolveModel(engine, model string) string {
	if engine != "claude" || strings.HasPrefix(model, "claude-") {
		return model
	}
	id := ""
	for _, sub := range c.subscriptions {
		if v := sub.Aliases[model]; v != "" && slices.Contains(sub.Models, v) && (id == "" || newerClaude(v, id)) {
			id = v
		}
	}
	if id == "" {
		return model
	}
	return id
}

func (c modelCatalog) claudeChoices() []string {
	var choices []string
	for _, name := range []string{"sonnet", "opus", "haiku", "fable"} {
		if id := c.resolveModel("claude", name); id != name && !slices.Contains(choices, id) {
			choices = append(choices, id)
		}
	}
	for _, sub := range c.subscriptions {
		for _, id := range sub.Models {
			if !slices.Contains(choices, id) {
				choices = append(choices, id)
			}
		}
	}
	return choices
}

func (c modelCatalog) offers(model string) bool {
	for _, sub := range c.subscriptions {
		if slices.Contains(sub.Models, model) {
			return true
		}
	}
	return false
}
