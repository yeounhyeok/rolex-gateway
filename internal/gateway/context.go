package gateway

import (
	"rolex/internal/backend/claude"
	"rolex/internal/continuity"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
)

// Snapshot config is immutable. Rotate access scope when changing profile trust.
func NewProfiled(db *store.Store, p func() telegram.Policy, resolve func(telegram.Scope) (claude.Config, bool), profile continuity.Profile) *Engine {
	g := New(db, p, Claude(func(s telegram.Scope) (claude.Config, bool) {
		cfg, ok := resolve(s)
		if !ok {
			return claude.Config{}, false
		}
		cfg.Prompt, ok = profile.Prompt(s)
		return cfg, ok
	}))
	g.attach(profile)
	return g
}
func (g *Engine) attach(profile continuity.Profile) {
	g.prepare = func(t *store.Turn) error {
		if _, ok := profile.Prompt(t.Scope); !ok {
			return telegram.Denied
		}
		var items []continuity.Item
		if t.Command == "/skill" {
			skill, task, e := profile.SkillContext(t.Scope, t.Text)
			if e != nil {
				return e
			}
			items = append(items, skill)
			t.Text = task
		} else if t.Scope.Kind == "dm" && (g.harness == nil || g.harness.lib.Notes == nil || !g.yolo) {
			// The live notebook already indexes both memory files for every chat.
			var e error
			items, e = profile.Memory(t.Scope, t.Text)
			if e != nil {
				return e
			}
		}
		var b strings.Builder
		for _, v := range items {
			seen, e := g.db.Supplied(*t, v.Name, v.Digest)
			if e != nil {
				return e
			}
			if seen {
				if strings.HasPrefix(v.Name, "skill:") {
					b.WriteString("[reuse " + v.Name + "]\n")
				}
				continue
			}
			if t.Supplied == nil {
				t.Supplied = make(map[string]string)
			}
			t.Supplied[v.Name] = v.Digest
			label := v.Name
			if strings.HasPrefix(label, "memory:") {
				label = "memory (reference only)"
			}
			b.WriteString("[" + label + "]\n" + v.Body + "\n[/reference]\n")
		}
		if b.Len() > 0 {
			t.Text = b.String() + t.Text
		}
		return nil
	}
}
