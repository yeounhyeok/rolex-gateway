// Package continuity selects bounded context locally, without a model call.
package continuity

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"rolex/internal/telegram"
	"strings"
	"unicode/utf8"
)

// The native skill catalog is separate from the legacy DM-only memory reader.
type Profile struct {
	SkillHome     string
	ForumDefault  bool
	Owner         telegram.Scope
	Home, Persona string
	Groups        map[telegram.Scope]string
	Skills        map[string]bool // approved category/name pairs, never inferred from history
}

var slug = regexp.MustCompile(`^[a-zA-Z0-9][-a-zA-Z0-9_]{0,80}$`)

func (p Profile) private(s telegram.Scope) bool {
	return s == p.Owner && s.Kind == "dm" && s.Thread == 0 && s.Sender > 0 && s.Sender == s.Chat && s.Profile != "" && s.Workspace != "" && s.Access != "" && s.Bot != ""
}
func (p Profile) Prompt(s telegram.Scope) (string, bool) {
	var x string
	if p.private(s) {
		x = p.Persona
	} else if s.Chat < 0 && (s.Kind == "topic" || s.Kind == "sender") {
		x = p.Groups[s]
		if x == "" && p.ForumDefault && s.Kind == "topic" && s.Thread > 0 {
			s.Thread = 1
			x = p.Groups[s]
		}
	}
	x = strings.TrimSpace(x)
	return x, x != "" && utf8.RuneCountInString(x) <= 8192
}
func read(home, path string, limit int64) (string, error) {
	if !filepath.IsAbs(home) || !filepath.IsLocal(path) {
		return "", telegram.Denied
	}
	root, e := os.OpenRoot(home)
	if e != nil {
		return "", telegram.Denied
	}
	defer root.Close()
	// Disallow even in-root symlinks (e.g. a skill pointing at a private file).
	acc := ""
	for _, part := range strings.Split(path, "/") {
		acc = filepath.Join(acc, part)
		info, err := root.Lstat(acc)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return "", telegram.Denied
		}
	}
	info, e := root.Stat(path)
	if e != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return "", telegram.Denied
	}
	f, e := root.Open(path)
	if e != nil {
		return "", telegram.Denied
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil || int64(len(b)) > limit || !utf8.Valid(b) || strings.IndexByte(string(b), 0) >= 0 {
		return "", telegram.Denied
	}
	return strings.TrimSpace(strings.ReplaceAll(string(b), "\r\n", "\n")), nil
}
func Persona(home, relative string) (string, error) {
	x, e := read(home, relative, 8192)
	if e != nil || x == "" || utf8.RuneCountInString(x) > 2000 {
		return "", telegram.Denied
	}
	return x, nil
}

type Item struct{ Name, Body, Digest string }

func item(name, body string) Item {
	return Item{name, body, fmt.Sprintf("%x", sha256.Sum256([]byte(body)))}
}

// Match only whole entries, no partial truncation of caveats. At most two.
func (p Profile) Memory(s telegram.Scope, query string) ([]Item, error) {
	if !p.private(s) {
		return nil, telegram.Denied
	}
	keys := map[string]bool{}
	for _, w := range strings.Fields(strings.ToLower(query)) {
		w = strings.Trim(w, ".,?!():;\"'")
		if utf8.RuneCountInString(w) >= 3 && len(w) <= 64 {
			keys[w] = true
		}
		if len(keys) >= 16 {
			break
		}
	}
	for _, w := range Terms(query) {
		if utf8.RuneCountInString(w) >= 3 {
			keys[w] = true
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	var out []Item
	for _, file := range []string{"USER.md", "MEMORY.md"} {
		x, e := read(p.Home, "memories/"+file, 65536)
		if e != nil {
			return nil, e
		}
		best, score := "", 0
		for _, entry := range strings.Split(x, "\n§\n") {
			entry = strings.TrimSpace(entry)
			if utf8.RuneCountInString(entry) > 320 {
				continue
			}
			low := strings.ToLower(entry)
			n := 0
			for w := range keys {
				if strings.Contains(low, w) {
					n++
				}
			}
			if n > score {
				best, score = entry, n
			}
		}
		if best != "" {
			v := item("memory:"+file, best)
			v.Name += ":" + v.Digest
			out = append(out, v)
		}
	}
	return out, nil
}

// Request: category/name[::Exact heading] followed by a newline and task.
func (p Profile) Skill(s telegram.Scope, arg string) (Item, string, error) {
	spec, task, ok := strings.Cut(arg, "\n")
	task = strings.TrimSpace(task)
	name, section, has := strings.Cut(strings.TrimSpace(spec), "::")
	allowed := p.private(s)
	root := p.Home
	if p.SkillHome != "" {
		root = p.SkillHome
		if s.Kind == "topic" {
			_, allowed = p.Prompt(s)
		}
	}
	for _, part := range strings.Split(name, "/") {
		if !slug.MatchString(part) {
			return Item{}, "", telegram.Denied
		}
	}
	if !ok || task == "" || !allowed || !p.Skills[name] || len(section) > 160 || has && section == "" {
		return Item{}, "", telegram.Denied
	}
	body, e := read(root, "skills/"+name+"/SKILL.md", 256<<10)
	if e != nil {
		return Item{}, "", e
	}
	if strings.HasPrefix(body, "---\n") {
		_, body, ok = strings.Cut(body, "\n---\n")
		if !ok {
			return Item{}, "", telegram.Denied
		}
	}
	if has && !(section == "*" && p.SkillHome != "") {
		body = excerpt(body, section)
	}
	body = strings.TrimSpace(body)
	if body == "" || p.SkillHome == "" && utf8.RuneCountInString(body) > 3000 {
		return Item{}, "", telegram.Denied
	}
	if p.SkillHome != "" {
		body = Compatible(body)
	}
	return item("skill:"+strings.TrimSpace(spec), body), task, nil
}
func excerpt(text, title string) string {
	lines := strings.Split(text, "\n")
	start, end, level := -1, len(lines), 0
	fence := ""
	for i, l := range lines {
		trim := strings.TrimSpace(l)
		if fence != "" {
			if trim == fence {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "~~~") {
			fence = trim[:3]
			continue
		}
		h, t, ok := strings.Cut(l, " ")
		if !ok || len(h) == 0 || len(h) > 6 || strings.Trim(h, "#") != "" {
			continue
		}
		if start >= 0 && len(h) <= level && end == len(lines) {
			end = i
		}
		if strings.TrimSpace(t) == title {
			if start >= 0 {
				return ""
			}
			start, level = i, len(h)
		}
	}
	if start < 0 || end <= start+1 || fence != "" {
		return ""
	}
	return strings.Join(lines[start:end], "\n")
}
