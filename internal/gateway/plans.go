package gateway

import (
	"fmt"
	"os"
	"regexp"
	"rolex/internal/continuity"
	"rolex/internal/store"
	"strings"
	"unicode/utf8"
)

var correction = regexp.MustCompile(`(?i)^(?:아니[, .]*|그거 |답변이 )?(?:틀렸|잘못됐|다시 확인해|다시 찾아봐|빠졌|누락됐|그게 아니|여전히 안|아직도 안|안되잖|안 되잖|wrong\b|incorrect\b|try again\b)`)
var noExperiment = regexp.MustCompile(`(?i)원문|직접|비교|목록|근거|검증|인용|요약|전체|전부|나열|예외|변경|설치|중단|재시작|삭제|수정|배포|실행해|고쳐|바꿔|꺼줘|켜줘|재부팅|업데이트|초기화|update|remove|install|reboot|fix|보안|의료|투자|법률|compare|summari[sz]e|verbatim|deploy|restart|delete`)
var statusQuery = regexp.MustCompile(`(?i)상태|점검|부하|먹통|느려|사용량|남았|돌고|살아|status|health|usage|uptime`)
var linuxHost = regexp.MustCompile(`(?i)서버|홈랩|linux|리눅스|ssh|노드|server|host|systemd`)
var modules = []struct {
	re  *regexp.Regexp
	key string
}{
	{regexp.MustCompile(`(?i)cpu|ram|메모리|부하|load|memory`), "load"},
	{regexp.MustCompile(`(?i)디스크|용량|저장공간|disk|storage`), "disk"},
	{regexp.MustCompile(`(?i)gpu|nvidia|그래픽|vram`), "gpu"},
	{regexp.MustCompile(`(?i)프로세스|느려|process`), "top"},
	{regexp.MustCompile(`(?i)컨테이너|도커|docker`), "docker"},
	{regexp.MustCompile(`(?i)systemd|먹통|장애|서비스`), "failed"},
}

// Suggest fixed names only. No host, command or argument from a message
// becomes executable code. The model verifies target and scope before use.
func probeChecks(q string, local bool) string {
	if !statusQuery.MatchString(q) || strings.Contains(strings.ToLower(q), "windows") || strings.Contains(q, "윈도") {
		return ""
	}
	var selected []string
	for _, m := range modules {
		if m.re.MatchString(q) {
			selected = append(selected, m.key)
		}
	}
	if len(selected) == 0 {
		if !local && !linuxHost.MatchString(q) {
			return ""
		}
		return "load,disk"
	}
	if !local && !linuxHost.MatchString(q) && !strings.Contains(strings.Join(selected, ","), "docker") {
		return ""
	}
	return strings.Join(selected, ",")
}

// Only shorten secondary, path-addressable notes with repeated term coverage.
// Preserve the primary evidence, caveats, unique query hits and all other sources.
var caveat = regexp.MustCompile(`(?i)주의|금지|필수|제외|아니|없|불가|경고|예외|이전|폐기|중단|변경|대신|단,|\b(no|never|except|not|deprecated|must|warning)\b`)

func focusNotes(hits []continuity.Hit, terms []string) ([]continuity.Hit, bool) {
	out := append([]continuity.Hit(nil), hits...)
	saved := 0
	for i, h := range hits {
		if i == 0 || h.Kind != "Obsidian" || !strings.HasSuffix(h.Name, ".md") || strings.Contains(h.Text, "…") {
			continue
		}
		var lines []string
		seen := map[string]bool{}
		for _, line := range strings.Split(h.Text, "\n") {
			keep := len(lines) == 0 || caveat.MatchString(line)
			low := strings.ToLower(line)
			matched := false
			for _, term := range terms {
				if strings.Contains(low, term) {
					matched = true
					keep = keep || !seen[term]
					seen[term] = true
				}
			}
			if keep || !matched {
				lines = append(lines, line)
			}
		}
		if short := strings.Join(lines, "\n"); short != h.Text {
			out[i].Text = short + "\n… (필요시 원문 확인)"
			saved += utf8.RuneCountInString(h.Text) - utf8.RuneCountInString(out[i].Text)
		}
	}
	return out, saved >= 100
}

func (g *Engine) plan(t *store.Turn, q string, r *continuity.Context) {
	if !g.yolo || !g.routing || t.Command != "" || t.Job != 0 || t.FileID != "" || len(t.Merged) > 0 {
		return
	}
	q = strings.TrimSpace(strings.ReplaceAll(q, "@"+t.Scope.Bot, ""))
	if correction.MatchString(q) {
		if err := g.db.CorrectPrevious(*t); err != nil {
			fmt.Fprintln(os.Stderr, "plan correction unavailable")
		}
		return
	}
	if continuity.Extended(q) || noExperiment.MatchString(q) || store.TopicRecall(q) || utf8.RuneCountInString(q) > 320 {
		return
	}
	if checks := probeChecks(q, r.Local); checks != "" {
		t.Plan = g.db.ChoosePlan(*t, "linux-status")
		if t.Plan.Focused {
			t.Text = "[요청 대상이 확인된 Linux 실측에만 python3 -B ~/.rolex/skills/devops/rolex-probe/probe.py HOST... -c " + checks + " 우선. HOST는 local 또는 기존 SSH 별칭. 부족하면 직접 조회.]\n" + t.Text
		}
	} else if focused, ok := focusNotes(r.Hits, r.Terms); ok {
		t.Plan = g.db.ChoosePlan(*t, "note-lookup")
		if t.Plan.Focused {
			r.Hits = focused
		}
	}
}
