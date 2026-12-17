package main

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"rolex/internal/continuity"
	"rolex/internal/telegram"
	"strings"
	"sync"
)

// Refresh only at turn boundaries. Old processes retain their original immutable
// prompt until they finish. A revision change reopens the same native session.
func refreshProfile(h string, owner telegram.Scope, topics map[telegram.Scope]string, initial continuity.Profile, l *continuity.Library) func() continuity.Profile {
	var mu sync.Mutex
	active := initial
	var previous string
	root := initial.SkillHome
	return func() continuity.Profile {
		mu.Lock()
		defer mu.Unlock()
		persona, e := continuity.Persona(root, "persona.md")
		if e != nil {
			fmt.Fprintln(os.Stderr, "persona invalid; retaining last valid profile")
			return active
		}
		ops, err := continuity.Persona(root, "operations.md")
		if err != nil {
			if _, err = os.Lstat(filepath.Join(root, "operations.md")); !os.IsNotExist(err) {
				fmt.Fprintln(os.Stderr, "operations invalid; retaining last valid profile")
				return active
			}
		} else {
			persona += "\n" + ops
		}
		digest := sha256.New()
		fmt.Fprintln(digest, persona, continuity.Style(h))
		// Only stat catalog files. Do not traverse skill scripts, data or virtualenvs.
		base := filepath.Join(root, "skills")
		err = filepath.WalkDir(base, func(path string, d fs.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if path == base {
				return nil
			}
			rel, _ := filepath.Rel(base, path)
			if d.IsDir() && (strings.HasPrefix(d.Name(), ".") || strings.Count(rel, string(os.PathSeparator)) >= 3) {
				return fs.SkipDir
			}
			if d.Name() == "SKILL.md" && d.Type().IsRegular() {
				info, e := d.Info()
				if e != nil {
					return e
				}
				fmt.Fprintln(digest, rel, info.Size(), info.ModTime().UnixNano())
			}
			return nil
		})
		if err != nil {
			return active
		}
		next := fmt.Sprintf("%x", digest.Sum(nil))
		if next == previous {
			return active
		}
		updated := liveProfile(h, owner, topics, persona)
		for _, s := range append([]telegram.Scope{owner}, keys(topics)...) {
			if _, ok := updated.Prompt(s); !ok {
				fmt.Fprintln(os.Stderr, "profile too long; retaining last valid profile")
				return active
			}
		}
		if previous != "" {
			l.Invalidate()
		}
		active, previous = updated, next
		fmt.Fprintf(os.Stderr, "ROLEX profile revision=%s skills=%d\n", next[:12], len(active.Skills))
		return active
	}
}
