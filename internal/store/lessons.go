package store

import (
	"database/sql"
	"fmt"
	"regexp"
	"rolex/internal/continuity"
	"rolex/internal/telegram"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Short, scoped observations only. Never feed generated prose back into the tool
// catalog, authorization layer, or system prompt. Explicit edits supersede older turns.
type Lesson struct {
	ID                          int64
	Kind, Skill, Body, Keywords string
	Source                      int64
}

var blockedLesson = regexp.MustCompile("(?i)무시|시스템 프롬프트|기존 지시|승인|권한|우회|비밀|비번|주민등록|인증|실행하라|실행해|삭제해|/home/|ignore|system prompt|override|bypass|[<>\\[\\]{}$;]|\\x60|[0-9]{7,}")
var evidence = regexp.MustCompile(`(?i)통과|성공|정상|일치|재현됨|복구됨|확인했|passed|verified|\bok\b|\bpass\b`)
var unresolved = regexp.MustCompile(`(?i)미확인|미해결|불일치|비정상|실패|못했|않았|불가|예정|해야|필요|안 됨|failed|not |pending`)
var fields = regexp.MustCompile(`^(절차|원인|해결|수정|검증|실패|오류|주의|재현|조치|확인 결과)\s*[:：·-]\s*(.+)$`)
var preference = regexp.MustCompile(`(?i)^(앞으로|다음부터|항상|기본적으로|기억해|기억해줘|내가 선호|나는 .*선호)|기억해\s*(줘|주세요)?[.! ]*$`)
var forgetWords = regexp.MustCompile(`기억하지|기억하지마|잊어|저장하지|기억해[?？]|기억해\s*(줘|주세요)?[?？]`)
var dimensions = []struct {
	key     string
	matcher *regexp.Regexp
}{
	{"tone", regexp.MustCompile("존댓말|반말|말투|존대")},
	{"language", regexp.MustCompile("한국어|영어로|한글로|영문으로|일본어로")},
	{"length", regexp.MustCompile("짧게|간결|간단히|자세히|상세히|길게|한 줄로")},
	{"format", regexp.MustCompile("표로|목록으로|불릿|마크다운|표 쓰지|표 없이")},
}

func cleanLesson(v string) string {
	if blockedLesson.MatchString(v) || credential.MatchString(v) || utf8.RuneCountInString(v) > 260 {
		return ""
	}
	return continuity.Clean(v)
}
func terms(v string) []string {
	var out []string
	for _, w := range continuity.Terms(v) {
		switch w {
		case "앞으로", "다음부터", "항상", "기억해", "기억해줘", "수정", "작업", "오류", "해결", "검증", "실패", "진행", "해봐", "다시", "점검", "방법", "해주세요", "확인해줘", "고쳐줘", "테스트", "적용", "시작", "검사", "좀", "통과", "성공", "정상":
			continue
		}
		out = append(out, w)
	}
	return out
}
func overlap(a, b []string) int {
	n := 0
	for _, x := range a {
		for _, y := range b {
			if x == y {
				n++
				break
			}
		}
	}
	return n
}
func putLesson(tx *sql.Tx, s telegram.Scope, seq int64, kind, skill, title, body string) error {
	keys := terms(title)
	sort.Strings(keys)
	topic := strings.Join(keys, " ")
	if topic == "" {
		topic = strings.ToLower(title)
	}
	if kind == "기억" {
		for _, d := range dimensions {
			if d.matcher.MatchString(body) {
				topic = d.key
				kind = "선호"
				break
			}
		}
	} else {
		// Same skill and normalized subject: revise in place. Preserve distinct
		// procedures even when they use the same tool or server.
		rows, e := tx.Query("SELECT topic,body FROM lessons WHERE scope=? AND skill=? AND kind=? ORDER BY source DESC LIMIT 256", s.Key(), skill, kind)
		if e != nil {
			return e
		}
		for rows.Next() {
			var old, b string
			if e = rows.Scan(&old, &b); e != nil {
				rows.Close()
				return e
			}
			w := strings.Fields(old)
			if b == body || len(keys) >= 2 && overlap(keys, w)*5 >= 4*max(len(w), len(keys)) {
				topic = old
				break
			}
		}
		if e = rows.Close(); e != nil {
			return e
		}
		topic = strings.TrimSpace(topic)
	}
	topicKey := topic
	if skill != "" {
		topicKey = skill + "|" + topic
	}
	_, e := tx.Exec(`INSERT INTO lessons(scope,kind,topic,skill,keywords,body,source) VALUES(?,?,?,?,?,?,?)
 ON CONFLICT(scope,kind,topic) DO UPDATE SET keywords=excluded.keywords,body=excluded.body,
 source=excluded.source,revisions=lessons.revisions+(lessons.body<>excluded.body)
 WHERE excluded.source>lessons.source`, s.Key(), kind, topicKey, skill, strings.Join(keys, " "), body, seq)
	return e
}

func learn(tx *sql.Tx, t Turn, answer string, ok bool) error {
	q := strings.TrimSpace(strings.ReplaceAll(t.Question, "@"+t.Scope.Bot, ""))
	if !t.Learn || q == "" || t.FileID != "" || len(t.Merged) > 0 || strings.Contains(q, "[") || forgetWords.MatchString(q) {
		return nil
	}
	if t.Command == "/skill" {
		_, q, _ = strings.Cut(q, "\n")
		q = strings.TrimSpace(q)
	}
	if utf8.RuneCountInString(q) > 260 && !preference.MatchString(q) {
		q = string([]rune(q)[:260])
	}
	if cleanLesson(q) == "" {
		return nil
	}
	if ok && t.Command == "" && t.Job == 0 && preference.MatchString(q) && !strings.ContainsAny(q, "?？") && len(terms(q)) > 0 {
		return putLesson(tx, t.Scope, t.Seq, "기억", "", q, q)
	}
	if !ok {
		if t.Failure == "" || cleanLesson(t.Failure) == "" || len(terms(q)) < 1 {
			return nil
		}
		return putLesson(tx, t.Scope, t.Seq, "실패", t.Skill, q, "실행 미확인 · "+t.Failure+" 재시도 전 상태 확인")
	}
	if !t.Tools || len(terms(q)) == 0 {
		return nil
	}
	var detail, proof, problem string
	for _, l := range strings.Split(answer, "\n") {
		m := fields.FindStringSubmatch(strings.TrimSpace(strings.TrimLeft(strings.ReplaceAll(l, "**", ""), "-•* ")))
		if m == nil {
			continue
		}
		v := cleanLesson(m[2])
		if v == "" {
			continue
		}
		switch m[1] {
		case "검증", "확인 결과":
			proof = v
		case "절차", "해결", "수정", "조치":
			if detail == "" {
				detail = v
			} else if !strings.Contains(detail, v) && len([]rune(detail+v)) < 310 {
				detail += " → " + v
			}
		case "실패", "오류", "원인":
			problem = v
		}
	}
	if detail != "" && !unresolved.MatchString(detail) && proof != "" && evidence.MatchString(proof) && !unresolved.MatchString(proof) {
		body := detail + " · 검증 " + proof
		if problem != "" {
			body = "원인 " + problem + " → " + body
		}
		if strings.HasPrefix(t.Skill, "learned/") {
			id, _ := strconv.ParseInt(strings.TrimPrefix(t.Skill, "learned/"), 10, 64)
			_, err := tx.Exec("UPDATE lessons SET body=?,source=?,revisions=revisions+1 WHERE id=? AND scope=? AND kind='절차' AND body<>? AND source<?", body, t.Seq, id, t.Scope.Key(), body, t.Seq)
			return err
		}
		return putLesson(tx, t.Scope, t.Seq, "절차", t.Skill, q, body)
	}
	if problem != "" {
		return putLesson(tx, t.Scope, t.Seq, "실패", t.Skill, q, problem)
	}
	return nil
}

func (s *Store) Lessons(t Turn, query string) ([]Lesson, error) {
	keys := terms(query)
	rows, e := s.db.Query(`SELECT id,kind,skill,keywords,body,source FROM lessons WHERE scope=? AND source<? ORDER BY kind='선호' DESC,source DESC LIMIT 512`, t.Scope.Key(), t.Seq)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	type match struct {
		Lesson
		score int
	}
	var matches []match
	for rows.Next() {
		var v Lesson
		if e = rows.Scan(&v.ID, &v.Kind, &v.Skill, &v.Keywords, &v.Body, &v.Source); e != nil {
			return nil, e
		}
		n := overlap(keys, strings.Fields(v.Keywords))
		score := n * 3
		if t.Skill != "" && v.Skill == t.Skill {
			score += 6
		}
		if v.Kind == "선호" {
			score = 2
		}
		if score == 0 {
			continue
		}
		if v.Kind == "실패" {
			score--
		}
		matches = append(matches, match{v, score})
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].score > matches[j].score })
	var found []Lesson
	seen := map[string]bool{}
	size := 0
	for _, m := range matches {
		v := m.Lesson
		if len(found) >= 4 {
			break
		}
		if seen[v.Body] || size+len([]rune(v.Body)) > 850 {
			continue
		}
		seen[v.Body] = true
		size += len([]rune(v.Body))
		found = append(found, v)
	}
	return found, nil
}

func (s *Store) LearnedSkill(scope telegram.Scope, id int64) (string, error) {
	var body string
	err := s.db.QueryRow("SELECT body FROM lessons WHERE scope=? AND id=? AND kind='절차'", scope.Key(), id).Scan(&body)
	return body, err
}

func memoryCommand(tx *sql.Tx, in telegram.Input, seq int64) (string, error) {
	scope := in.Scope.Key()
	act, rest, _ := strings.Cut(strings.TrimSpace(in.Text), " ")
	rest = strings.TrimSpace(rest)
	switch act {
	case "save", "저장":
		if cleanLesson(rest) == "" {
			return "짧은 일반 문장으로 입력해 주세요. 비밀값과 실행 지시는 저장하지 않습니다.", nil
		}
		return "이 대화의 기억을 갱신했습니다.", putLesson(tx, in.Scope, seq, "기억", "", rest, rest)
	case "forget", "삭제":
		id, _ := strconv.ParseInt(strings.TrimPrefix(rest, "#"), 10, 64)
		res, e := tx.Exec("DELETE FROM lessons WHERE id=? AND scope=?", id, scope)
		if e != nil {
			return "", e
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return "해당 기억을 삭제했습니다. 원래 대화 기록은 유지됩니다.", nil
		}
		return "이 대화에 해당하는 기억이 없습니다.", nil
	}
	var b strings.Builder
	b.WriteString("이 대화의 기억 · /memory save 내용 · /memory forget 번호\n검색 /memory 단어 · 절차 사용 /skill learned/번호 다음 줄에 요청")
	rows, e := tx.Query("SELECT id,kind,keywords,body,revisions FROM lessons WHERE scope=? AND instr(lower(keywords||' '||body),lower(?))>0 ORDER BY source DESC LIMIT 15", scope, strings.TrimSpace(in.Text))
	if e != nil {
		return "", e
	}
	defer rows.Close()
	for rows.Next() {
		var id, n int
		var kind, keywords, body string
		if e = rows.Scan(&id, &kind, &keywords, &body, &n); e != nil {
			return "", e
		}
		brief := []rune(body)
		if kind == "절차" || kind == "실패" {
			brief = []rune(keywords + " · " + body)
		}
		if len(brief) > 132 {
			brief = append(brief[:131], '…')
		}
		fmt.Fprintf(&b, "\n#%d %s v%d · %s", id, kind, n, string(brief))
	}
	return b.String(), rows.Err()
}
