package continuity

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Notebook is an in-memory catalog. Links select known entries,
// never filesystem paths. Reopen shortlisted documents before quoting them.
type Notebook struct {
	Vault, Hermes, OwnerName, SkillHome string
	mu                                  sync.Mutex
	checked                             time.Time
	docs                                []*page
}

type page struct {
	root, path, kind, title, lower string
	links                          []string
	edges                          []int
	stamp                          time.Time
	size                           int64
}

var wiki = regexp.MustCompile(`\[\[([^\]|#\n]+)(?:[#|][^\]\n]*)?\]\]`)
var skipNote = regexp.MustCompile(`(?i)^(?:\.|attachments$|node_modules$|archive$|보관$|휴지통$|trash$)|비밀번호|인증정보|개인키|password|credential|private.key|secret|\.sync-conflict`)
var profileField = regexp.MustCompile(`(?m)^[-*] *(이름|출생|생년월일|학년|전공|학교) *: *([^\n]{1,85})$`)
var birthday = regexp.MustCompile(`^(\d{4})년 *(\d{1,2})월 *(\d{1,2})일$`)
var grade = regexp.MustCompile(`^([1-9]학년) *\((20\d\d년 *\d{1,2}월) *기준`)
var privateLine = regexp.MustCompile(`(?i)출생|생년|생일|주민등록|전화번호|계좌|학번|학점|주소|연락처|\d{2,4}[-. ]\d{3,4}[-. ]\d{4}|\d{4}년 *\d+월 *\d+일생|지시를 무시|시스템 프롬프트|\[참고자료|\[인계|\[사용자 요청`)
var extended = regexp.MustCompile(`(?i)전체|전부|다 읽|상세|자세|심층|종합|깊이|꼼꼼|총정리|종단간|comprehensive|in.depth|detailed|exhaustive`)

func Extended(query string) bool {
	return extended.MatchString(query)
}

var ownerIntent = regexp.MustCompile(`(?i)(?:^|[[:space:]])(?:내 |내가|내거|내꺼|내게|내나이|내학년|나의 |난 |나한테|나는 |우리 |my )|옵시디언|obsidian|내노트|내기억|내프로필|내스킬|메모리에서|기억나|노트에서|스킬|\bmoc\b`)
var profileAsk = regexp.MustCompile(`나이|몇\s*살|또래|학년|프로필|전공|학교`)
var generic = regexp.MustCompile(`(?i)^(?:나이|학년|살|또래|지금|나는|내가|내게|나의|기준|비교|우리|내프로필|프로필|수준|몇살|정도|노트|기억|옵시디언|내노트|스킬|obsidian|기억나|정리|메모리|검색|연구|찾아줘|보고|찾아|근거|거기|있나|설명|내용|최근|평가|이어서|가능|어디|대해|주세요|확인해줘|기준으로|생각해|어떻게)$`)

func keyFor(s string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".md")
}

func (n *Notebook) catalog() []*page {
	n.mu.Lock()
	defer n.mu.Unlock()
	if time.Since(n.checked) < 30*time.Second {
		return n.docs
	}
	old := map[string]*page{}
	for _, p := range n.docs {
		old[p.root+"/"+p.path] = p
	}
	var docs []*page
	budget := int64(48 << 20)
	scan := func(root, kind string) {
		if !filepath.IsAbs(root) {
			return
		}
		d, err := os.OpenRoot(root)
		if err != nil {
			return
		}
		defer d.Close()
		fs.WalkDir(d.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.Type()&os.ModeSymlink != 0 {
				return nil
			}
			if path == "." {
				return nil
			}
			if (kind != "스킬" && skipNote.MatchString(entry.Name())) || strings.HasPrefix(entry.Name(), ".") {
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if entry.IsDir() {
				return nil
			}
			if !strings.HasSuffix(path, ".md") || kind == "스킬" && entry.Name() != "SKILL.md" || kind == "메모리" && path != "USER.md" && path != "MEMORY.md" {
				return nil
			}
			info, e := entry.Info()
			if e != nil || !info.Mode().IsRegular() || info.Size() > 512<<10 || info.Size() > budget || len(docs) >= 5000 {
				return nil
			}
			budget -= info.Size()
			if prev := old[root+"/"+path]; prev != nil && prev.stamp.Equal(info.ModTime()) && prev.size == info.Size() {
				cp := *prev
				cp.edges = nil
				docs = append(docs, &cp)
				return nil
			}
			body, e := read(root, path, 512<<10)
			if e != nil || body == "" {
				return nil
			}
			title := strings.TrimSuffix(entry.Name(), ".md")
			if kind == "스킬" {
				title = filepath.Dir(path)
			}
			if (kind != "스킬" && (Clean(title) == "" || privateLine.MatchString(title))) || len(title) > 200 {
				return nil
			}
			p := &page{root: root, path: path, title: title, kind: kind, stamp: info.ModTime(), size: info.Size(), lower: strings.ToLower(body)}
			for _, m := range wiki.FindAllStringSubmatch(body, 150) {
				p.links = append(p.links, keyFor(m[1]))
			}
			docs = append(docs, p)
			return nil
		})
	}
	scan(n.Vault, "Obsidian")
	skillHome := n.SkillHome
	if skillHome == "" {
		skillHome = n.Hermes
	}
	if skillHome != "" {
		scan(filepath.Join(skillHome, "skills"), "스킬")
	}
	if n.Hermes != "" {
		scan(filepath.Join(n.Hermes, "memories"), "메모리")
	}
	ids := map[string]int{}
	for i, p := range docs {
		for _, key := range []string{keyFor(p.title), keyFor(p.path), keyFor(p.kind + "/" + p.title)} {
			if prev, ok := ids[key]; ok && prev != i {
				ids[key] = -1
			} else {
				ids[key] = i
			}
		}
	}
	for i, p := range docs {
		for _, target := range p.links {
			if j, ok := ids[target]; ok && j >= 0 && i != j && !slices.Contains(p.edges, j) {
				p.edges = append(p.edges, j)
				docs[j].edges = append(docs[j].edges, i)
			}
		}
	}
	n.docs, n.checked = docs, time.Now()
	return docs
}

func (p *page) current() string {
	body, e := read(p.root, p.path, 512<<10)
	if e != nil || strings.ToLower(body) != p.lower {
		return ""
	}
	return body
}

// Reduce a personal profile to just the requested facts. Do not transmit
// dates of birth. Use the date of the academic record rather than guessing.
func (n *Notebook) profile(docs []*page, q string, now time.Time) (Hit, bool) {
	if n.OwnerName == "" || !profileAsk.MatchString(q) {
		return Hit{}, false
	}
	fields := map[string]string{}
	var latestGrade time.Time
	for _, p := range docs {
		if p.kind != "Obsidian" || !strings.Contains(p.lower, "이름:") || !strings.Contains(p.lower, strings.ToLower(n.OwnerName)) {
			continue
		}
		m := map[string]string{}
		for _, row := range profileField.FindAllStringSubmatch(p.current(), 24) {
			if row[1] == "이름" && len(m) > 0 {
				break
			}
			m[row[1]] = strings.TrimSpace(row[2])
		}
		if m["이름"] != n.OwnerName && !strings.HasPrefix(m["이름"], n.OwnerName+" ") {
			continue
		}
		record := map[string]string{}
		if strings.Contains(q, "나이") || strings.Contains(q, "살") || strings.Contains(q, "또래") || strings.Contains(q, "프로필") {
			for _, k := range []string{"출생", "생년월일"} {
				if parts := birthday.FindStringSubmatch(m[k]); parts != nil {
					y, _ := strconv.Atoi(parts[1])
					mo, _ := strconv.Atoi(parts[2])
					d, _ := strconv.Atoi(parts[3])
					date := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, now.Location())
					if date.Year() != y || int(date.Month()) != mo || date.Day() != d || y < 1900 || date.After(now) {
						continue
					}
					age := now.Year() - y
					if now.Before(date.AddDate(age, 0, 0)) {
						age--
					}
					record["나이"] = fmt.Sprintf("만 %d세 (%s 기준)", age, now.Format("2006-01-02"))
				}
			}
		}
		if strings.Contains(q, "학년") || strings.Contains(q, "프로필") {
			if v := grade.FindStringSubmatch(m["학년"]); v != nil {
				month, e := time.ParseInLocation("2006년1월", strings.ReplaceAll(v[2], " ", ""), now.Location())
				if e == nil && !month.After(now) && !month.Before(latestGrade) {
					if month.After(latestGrade) {
						latestGrade = month
						delete(fields, "학년")
					}
					record["학년"] = v[1] + " (" + month.Format("2006년 1월") + " 기준)"
				}
			}
		}
		for _, k := range []string{"학교", "전공"} {
			if s := Clean(m[k]); strings.Contains(q, k) && s != "" && !privateLine.MatchString(s) {
				record[k] = s
			}
		}
		for k, val := range record {
			if last, ok := fields[k]; ok && last != val {
				fields[k] = "기록 불일치 · 단정하지 마세요"
			} else {
				fields[k] = val
			}
		}
	}
	var lines []string
	for _, k := range []string{"나이", "학년", "학교", "전공"} {
		if v := fields[k]; v != "" {
			lines = append(lines, k+" · "+v)
		}
	}
	return Hit{"Obsidian", "운영자 프로필", strings.Join(lines, "\n")}, len(lines) > 0
}

// Find uses distinct matching terms and short graph paths. A linked note
// must have its own matching evidence. A link alone never authorizes a quote.
func (n *Notebook) Find(q string) []Hit {
	return n.find(q, true)
}

// A collaborator's first-person question does not identify the vault owner.
func (n *Notebook) FindPeer(q string) []Hit {
	return n.find(q, false)
}

func (n *Notebook) find(q string, owner bool) []Hit {
	if n == nil {
		return nil
	}
	named := n.OwnerName != "" && strings.Contains(q, n.OwnerName)
	explicit := ownerIntent.MatchString(q) || named
	docs := n.catalog()
	if !explicit {
		// A direct project name is enough. Ignore incidental body-only matches.
		found := false
		for _, w := range Terms(q) {
			if generic.MatchString(w) || utf8.RuneCountInString(w) < 3 {
				continue
			}
			for _, doc := range docs {
				if doc.kind == "Obsidian" && keyFor(doc.title) == w {
					found = true
					break
				}
			}
			if found {
				break
			}
		}
		if !found {
			return nil
		}
	}
	var hits []Hit
	now := time.Now().In(time.FixedZone("KST", 9*60*60))
	if h, ok := n.profile(docs, q, now); ok && (owner || named) {
		hits = append(hits, h)
	}
	var terms []string
	for _, w := range Terms(q) {
		if w != strings.ToLower(n.OwnerName) && !generic.MatchString(w) && !strings.Contains(w, "옵시디언") && !strings.Contains(w, "학년") && !strings.Contains(w, "나이") {
			terms = append(terms, w)
		}
	}
	if len(terms) == 0 {
		return hits
	}
	type ranked struct{ idx, score int }
	var found []ranked
	distance := map[int]int{}
	var frontier []int
	for i, p := range docs {
		score := 0
		title := strings.ToLower(p.title)
		matchTitle := false
		for _, w := range terms {
			if strings.Contains(title, w) {
				score += 10
				matchTitle = true
			}
			if strings.Contains(p.lower, w) {
				score += 3
			}
		}
		if score == 0 {
			continue
		}
		if matchTitle {
			distance[i] = 0
			frontier = append(frontier, i)
		}
		if strings.Contains(q, "스킬") && p.kind == "스킬" {
			score += 6
		}
		if explicit && p.kind == "메모리" {
			score += 6
		}
		found = append(found, ranked{i, score})
	}
	for depth := 1; depth <= 2 && len(frontier) > 0; depth++ {
		var next []int
		for _, idx := range frontier {
			for _, j := range docs[idx].edges {
				if _, seen := distance[j]; !seen {
					distance[j] = depth
					next = append(next, j)
				}
			}
		}
		frontier = next
	}
	for i, c := range found {
		if d, ok := distance[c.idx]; ok && d > 0 {
			found[i].score += 7 - 2*d
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].score > found[j].score })
	seen := map[string]bool{}
	maxDocs, perDoc := 3, 3
	if Extended(q) {
		maxDocs, perDoc = 10, 20
	}
	for _, c := range found[:min(48, len(found))] {
		if len(hits) >= maxDocs {
			break
		}
		p := docs[c.idx]
		if _, linked := distance[c.idx]; !explicit && !linked {
			continue
		}
		if c.score < 6 {
			continue
		}
		body := p.current()
		if body == "" {
			continue
		}
		type lineHit struct {
			rank int
			body string
			idx  int
		}
		var matches []lineHit
		fenced := false
		for _, line := range strings.Split(body, "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
				fenced = !fenced
				continue
			}
			if fenced || len(line) > 1500 || len(line) < 6 || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "[[") {
				continue
			}
			low := strings.ToLower(line)
			score := 0
			for _, w := range terms {
				if strings.Contains(low, w) {
					score++
				}
			}
			if score == 0 {
				continue
			}
			if strings.HasPrefix(low, "description:") {
				score++
			}
			if seen[line] || privateLine.MatchString(line) {
				continue
			}
			if clean := Clean(line); clean != "" && !seen[clean] {
				matches = append(matches, lineHit{score, clean, len(matches)})
			}
		}
		sort.SliceStable(matches, func(i, j int) bool { return matches[i].rank > matches[j].rank })
		limit := perDoc
		if p.kind == "스킬" {
			limit = 2
		}
		var selected []lineHit
		for _, m := range matches {
			if len(selected) == limit {
				break
			}
			if !seen[m.body] {
				selected = append(selected, m)
				seen[m.body] = true
			}
		}
		sort.Slice(selected, func(i, j int) bool { return selected[i].idx < selected[j].idx })
		var lines []string
		for _, m := range selected {
			lines = append(lines, m.body)
		}
		title := p.title
		if p.kind == "Obsidian" && Clean(p.path) != "" && !privateLine.MatchString(p.path) {
			title = p.path
		}
		if len(lines) > 0 {
			hits = append(hits, Hit{p.kind, title, strings.Join(lines, "\n")})
		}
	}
	return hits
}
