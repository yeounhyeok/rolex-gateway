package continuity

import (
	"fmt"
	"regexp"
	"rolex/internal/telegram"
	"sort"
	"strings"
	"unicode/utf8"
)

var essentialHeading = regexp.MustCompile(`(?i)prerequisite|before you|safety|warning|must read|mandatory|guardrail|필수|주의|금지|사전 조건|시작 전`)

// Explicit sections and ::* are exact reads. Long unqualified requests get
// a navigable outline plus task-relevant complete sections. The file itself
// remains available to the tool, including sections not chosen automatically.
func (p Profile) SkillContext(s telegram.Scope, arg string) (Item, string, error) {
	full, task, err := p.Skill(s, arg)
	if err != nil || p.SkillHome == "" || utf8.RuneCountInString(full.Body) <= 4000 {
		return full, task, err
	}
	spec, _, _ := strings.Cut(arg, "\n")
	if strings.Contains(spec, "::") {
		return full, task, nil
	}
	preview := compactSkill(full, task)
	return item(preview.Name, Compatible(preview.Body)), task, nil
}

func compactSkill(full Item, task string) Item {
	type section struct {
		start, end, score int
		title             string
	}
	lines := strings.Split(full.Body, "\n")
	sections := []section{{title: "소개"}}
	fence := ""
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if fence != "" {
			if trim == fence {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(trim, "~~~") || strings.HasPrefix(trim, "```") {
			fence = trim[:3]
			continue
		}
		hash, title, ok := strings.Cut(line, " ")
		if !ok || len(hash) < 1 || len(hash) > 6 || strings.Trim(hash, "#") != "" {
			continue
		}
		last := &sections[len(sections)-1]
		if i == 0 {
			last.title = title
			continue
		}
		last.end = i
		sections = append(sections, section{start: i, title: title})
	}
	sections[len(sections)-1].end = len(lines)
	keys := Terms(task)
	var outline strings.Builder
	for i := range sections {
		sec := &sections[i]
		if outline.Len() < 1600 {
			fmt.Fprintf(&outline, "%d %s\n", sec.start+1, cut(sec.title, 64))
		} else if !strings.HasSuffix(outline.String(), "…\n") {
			outline.WriteString("…\n")
		}
		name := strings.ToLower(sec.title)
		body := strings.ToLower(strings.Join(lines[sec.start:sec.end], "\n"))
		if essentialHeading.MatchString(name) {
			sec.score = 100
		}
		for _, key := range keys {
			if strings.Contains(name, key) {
				sec.score += 12
			}
			if strings.Contains(body, key) {
				sec.score += 2
			}
		}
	}
	sort.SliceStable(sections, func(i, j int) bool { return sections[i].score > sections[j].score })
	var excerpts []string
	budget := 2200
	for _, sec := range sections {
		if sec.score == 0 || len(excerpts) >= 3 {
			break
		}
		text := strings.TrimSpace(strings.Join(lines[sec.start:sec.end], "\n"))
		n := utf8.RuneCountInString(text)
		if n > budget || text == "" {
			continue
		}
		excerpts = append(excerpts, text)
		budget -= n
	}
	path := strings.TrimPrefix(full.Name, "skill:")
	summary := fmt.Sprintf("스킬 발췌 · 원문 ~/.rolex/skills/%s/SKILL.md\n필수 지침과 관련 절이 빠졌으면 실행 전에 원문에서 확인하세요. 줄 번호는 머리말 제외 본문 기준입니다.\n%s%s", path, outline.String(), strings.Join(excerpts, "\n"))
	result := item(full.Name, summary)
	// A change outside the excerpt also invalidates a cached reference.
	result.Digest = item(full.Name, full.Digest+result.Digest).Digest
	return result
}
