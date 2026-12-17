package continuity

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Library indexes bounded, read-only reference material. No path or command
// comes from a Telegram message. Only matched lines reach the native process.
type Library struct {
	Hermes, Repo, Vault string
	Notes               *Notebook
	mu                  sync.Mutex
	refreshed           time.Time
	docs                []document
}
type document struct {
	kind, name string
	lines      []string
}
type Hit struct{ Kind, Name, Text string }
type Context struct {
	Hits  []Hit
	Local bool
	Terms []string
}

var words = regexp.MustCompile(`[a-zA-Z0-9]+(?:[.-][a-zA-Z0-9]+)*|[가-힣]+`)
var domain = regexp.MustCompile(`(?i)\b[a-z0-9-]+(?:\.[a-z0-9-]+)*\.yeoun\.org\b`)
var sensitive = regexp.MustCompile("(?i)password|passwd|secret|api[-_ ]?key|token|cookie|authorization|bearer|BEGIN .*KEY|credentials|비밀|비밀번호|인증키|private[-_ ]?key|\\.env|\\.ssh|ssh-|[a-z0-9_]{32,}|[0-9]{7,}|@|https?://|ignore (all |the )?(previous|prior)|<[/!]|\\[/?reference|\\$\\(|[{}]|sudo |curl |rm -|ssh |/home/|/root/|-----|[[:cntrl:]]")
var addr = regexp.MustCompile(`\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}\b`)
var filler = regexp.MustCompile(`^(에서|에서는|으로|있어|어디|오늘|뭐가|우리|지금|어때|어떻게|이거|저거|그거|그리고|있는|어떤|하는거|하는|하면|하고|다시|기존|알려줘|확인|해줘|사용|말해줘|이전|요청|관련|대해서|정보|여기|서버|문제|질문|설정|reply|only|answer|just|give|say|explain|hello|thanks|would|could|should|the|and|for|how|what|with|you|can|from|this|that|use|are|your|not|tool|when|all|please|why|does|was|any|app|org|com|www|new|yes|no|off|on|it|in|of|is|at|to|or|if|an|as|by|my|me|ok)$`)

func Terms(query string) []string {
	seen := map[string]bool{}
	var out []string
	for _, w := range words.FindAllString(strings.ToLower(query), 80) {
		if len(out) >= 16 {
			break
		}
		for _, suffix := range []string{"에서는", "으로는", "에서", "으로", "하고", "이랑", "처럼", "까지", "은", "는", "이", "가", "를", "을", "에", "도", "로", "랑", "와", "과"} {
			if v, ok := strings.CutSuffix(w, suffix); ok && utf8.RuneCountInString(v) >= 2 {
				w = v
				break
			}
		}
		if seen[w] || filler.MatchString(w) || utf8.RuneCountInString(w) < 2 || len(w) > 80 || w[0] >= '0' && w[0] <= '9' {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	return out
}
func Clean(line string) string {
	s := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(line, "<br>", " "), "<br/>", " "))
	if s == "" || len(s) > 1500 || sensitive.MatchString(s) {
		return ""
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return ""
		}
	}
	s = addr.ReplaceAllString(s, "(내부 주소)")
	return strings.Join(strings.Fields(s), " ")
}
func linesOf(body string) []string {
	var lines []string
	for _, l := range strings.Split(body, "\n") {
		if s := Clean(l); s != "" {
			lines = append(lines, s)
		}
	}
	return lines
}
func (l *Library) Warm() {
	l.load()
	if l.Notes != nil {
		l.Notes.catalog()
	}
}
func (l *Library) load() []document {
	l.mu.Lock()
	defer l.mu.Unlock()
	if time.Since(l.refreshed) < 5*time.Minute {
		return l.docs
	}
	var docs []document
	add := func(kind, base, rel string) {
		if base == "" {
			return
		}
		if b, e := read(base, rel, 256<<10); e == nil {
			docs = append(docs, document{kind, filepath.Base(rel), linesOf(b)})
		}
	}
	add("IaC", l.Repo, "README.md")
	if l.Repo != "" {
		entries, _ := os.ReadDir(filepath.Join(l.Repo, "docs"))
		for _, f := range entries {
			if strings.HasSuffix(f.Name(), ".md") && Clean(f.Name()) != "" {
				add("IaC", l.Repo, "docs/"+f.Name())
			}
		}
		// Directory names map compose services to nodes without reading .env or volumes.
		if root, e := os.OpenRoot(l.Repo); e == nil {
			defer root.Close()
			nodes, _ := os.ReadDir(filepath.Join(l.Repo, "compose"))
			for _, node := range nodes {
				if !node.IsDir() || !slug.MatchString(node.Name()) {
					continue
				}
				dir, e := root.Open("compose/" + node.Name())
				if e != nil {
					continue
				}
				services, _ := dir.ReadDir(250)
				dir.Close()
				var names []string
				for _, f := range services {
					if f.IsDir() && slug.MatchString(f.Name()) {
						names = append(names, f.Name())
					}
				}
				sort.Strings(names)
				if len(names) > 0 {
					docs = append(docs, document{"배치", "compose/" + node.Name(), []string{node.Name() + " → " + strings.Join(names, ", ")}})
				}
			}
		}
	}
	for _, name := range []string{"홈랩 운영 퀵레퍼런스 (LLM용).md", "노드 사양 종합 (2026-10-27).md"} {
		add("Obsidian", l.Vault, "개발·인프라·홈랩/홈서버/"+name)
	}
	// Only select relevant prose. Never execute a skill, follow references or
	// present an installed skill as a tool grant.
	home := l.Hermes
	if l.Notes != nil && l.Notes.SkillHome != "" {
		home = l.Notes.SkillHome
	}
	if home != "" {
		root, e := os.OpenRoot(home)
		if e == nil {
			defer root.Close()
			for _, pattern := range []string{"skills/*/SKILL.md", "skills/*/*/SKILL.md", "skills/*/*/*/SKILL.md"} {
				paths, _ := fs.Glob(root.FS(), pattern)
				for _, rel := range paths {
					id := strings.TrimSuffix(strings.TrimPrefix(rel, "skills/"), "/SKILL.md")
					if len(id) > 110 {
						continue
					}
					good := true
					for _, part := range strings.Split(id, "/") {
						if !slug.MatchString(part) {
							good = false
						}
					}
					if !good {
						continue
					}
					b, e := read(home, rel, 256<<10)
					if e != nil {
						continue
					}
					var ls []string
					inCode := false
					for _, line := range strings.Split(b, "\n") {
						s := strings.TrimSpace(line)
						if strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~") {
							inCode = !inCode
							continue
						}
						if inCode || strings.HasPrefix(s, "related_skills:") || strings.HasPrefix(s, "name:") {
							continue
						}
						if x := Clean(s); x != "" {
							ls = append(ls, x)
						}
					}
					docs = append(docs, document{"스킬", id, ls})
				}
			}
		}
	}
	l.docs, l.refreshed = docs, time.Now()
	return docs
}
func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
func (l *Library) Lookup(query string) Context {
	switch strings.TrimSpace(strings.ToLower(query)) {
	case "안녕", "안녕하세요", "고마워", "감사합니다", "ㅇㅋ", "응", "네", "hi", "hello", "thanks", "ok":
		return Context{}
	}
	out := Context{Terms: Terms(query), Local: domain.MatchString(query)}
	if len(out.Terms) == 0 {
		return out
	}
	type candidate struct {
		n int
		h Hit
	}
	var results []candidate
	count, chars := 4, 1000
	if Extended(query) {
		count, chars = 16, 6000
	}
	for _, d := range l.load() {
		type match struct {
			weight int
			line   string
		}
		var top []match
		name := strings.ToLower(d.name)
		best := 0
		for _, x := range d.lines {
			score := 0
			lower := strings.ToLower(x)
			for _, w := range out.Terms {
				at := strings.Index(lower, w)
				if at < 0 {
					continue
				}
				if w[0] >= 'a' && w[0] <= 'z' && (at > 0 && lower[at-1] >= 'a' && lower[at-1] <= 'z' || at+len(w) < len(lower) && lower[at+len(w)] >= 'a' && lower[at+len(w)] <= 'z') {
					continue
				}
				score += 3
				if strings.Contains(name, w) {
					score += 8
				}
				if strings.Contains(w, ".") {
					score += 8
				}
				if strings.HasPrefix(x, "description:") {
					score += 5
				}
			}
			if score == 0 {
				continue
			}
			if strings.HasPrefix(x, "|") && strings.Contains(x, "**") {
				score += 7
			}
			if d.kind == "IaC" && strings.HasPrefix(x, "# ") {
				score += 3
			}
			if score > best {
				best = score
			}
			top = append(top, match{score, x})
		}
		if best == 0 {
			continue
		}
		sort.SliceStable(top, func(i, j int) bool { return top[i].weight > top[j].weight })
		var lines []string
		if d.kind == "IaC" && d.name != "README.md" && best >= 9 {
			// Include the short architecture overview even when a node name only
			// appears in the heading. Keep adjacent lines in their original order.
			for _, line := range d.lines[:min(10, len(d.lines))] {
				if len(line) > 8 && (strings.Contains(line, "→") || strings.Contains(line, "▼") || strings.Contains(line, "socket") || strings.Contains(line, "←") || strings.HasPrefix(line, "# ") || strings.Contains(line, "GPU")) {
					lines = append(lines, cut(line, 186))
				}
			}
		}
		for _, m := range top[:min(count, len(top))] {
			if len(lines) < count+3 && !slices.Contains(lines, cut(m.line, 186)) {
				lines = append(lines, cut(m.line, chars))
			}
		}
		results = append(results, candidate{best, Hit{d.kind, d.name, strings.Join(lines, "\n")}})
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].n > results[j].n })
	limits := map[string]int{"IaC": 2, "배치": 2, "스킬": 2, "Obsidian": 1}
	for _, r := range results {
		h := r.h
		if limits[h.Kind] == 0 || (h.Kind == "스킬" && r.n < 8) || ((h.Kind == "Obsidian" || h.Kind == "IaC") && r.n < 6 && !out.Local) {
			continue
		}
		limits[h.Kind]--
		if h.Kind == "배치" || h.Kind == "IaC" && r.n >= 9 || h.Kind == "Obsidian" && r.n >= 10 {
			out.Local = true
		}
		if h.Kind == "스킬" {
			h.Text = cut(h.Text, 480)
		} else if h.Kind == "Obsidian" {
			h.Text = cut(h.Text, chars)
		}
		out.Hits = append(out.Hits, h)
	}
	return out
}

// Read the style section only. Operational privileges come from the gateway.
func Style(home string) string {
	b, e := read(home, "SOUL.md", 32<<10)
	if e != nil {
		return ""
	}
	var out []string
	active := false
	for _, line := range strings.Split(b, "\n") {
		if strings.HasPrefix(line, "## ") {
			active = strings.HasPrefix(line, "## 말투")
			continue
		}
		if active && strings.HasPrefix(line, "- ") {
			if x := Clean(line); x != "" {
				out = append(out, x)
			}
		}
	}
	return cut(strings.Join(out, "\n"), 355)
}

func (l *Library) Invalidate() {
	l.mu.Lock()
	l.refreshed = time.Time{}
	l.mu.Unlock()
	if n := l.Notes; n != nil {
		n.mu.Lock()
		n.checked = time.Time{}
		n.mu.Unlock()
	}
}
