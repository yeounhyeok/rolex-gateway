package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// A segment is a physical CLI transcript within one logical conversation.
// Keep the provider, login, routing, recall boundary and other sessions intact.
type Segment struct {
	Session                    string
	Bridge                     string
	previous                   string
	previousInput, idle, floor int64
}

func (t Turn) SessionID() string {
	if t.Session != "" {
		return t.Session
	}
	return t.Native
}

// Initial operating thresholds, not assumptions about a provider's cache TTL.
// Avoid trading a likely cache hit for a cold system prompt.
func coldWindow(backend string, input, idle int64) bool {
	switch backend {
	case "codex":
		return input >= 65536 && idle >= 4*3600
	case "claude", "anthropic-api", "agy":
		return input >= 32768 && idle >= 90*60
	}
	return false
}

var dependsOnHistory = regexp.MustCompile(`(?i)이어|계속|저번|아까|그거|그것|그게|이거|이게|이것|저거|저게|그럼|그렇|그런|이런|기존|해당|전처럼|이전|다시|앞서|어제|방금|하던|했[던어지나]|말한|나머지|마저|거기|그대로|관련해서|추가|기억|히스토리|대화|문맥|맥락|재개|결과|후속|어디까지|진행|끝났|작업|파일|음성|사진|이미지|첨부|스크린샷|승인|삭제|중단|변경|배포|실행|수정|고쳐|바꿔|#[0-9]|\b(it|them|those|this|that|these|its|they|there|same|continue|again|resume|previous|prior|above|last|earlier|more|rest|history|remember|delete|change|deploy|restart|run|edit|fix|file|image)\b`)
var standaloneQuestion = regexp.MustCompile(`(?i)[?？]|어떻|어때|뭐|무슨|어디|언제|왜|어떤|얼마|인가|일까|있나|알려|설명|궁금|찾아|검색|추천|비교|정리|조사|분석|점검|요약|\b(what|why|which|when|where|how|explain|find|compare|research|check)\b`)

// A concrete size immediately before "이런거" is an example, not by itself
// a reference to a prior turn. Never change the text sent to the model.
var sizeExample = regexp.MustCompile(`(?i)\b[0-9]+(?:\.[0-9]+)?(?:[kmgt]i?b|b|[km]hz|ghz|[km]w)\s*이런\s*(?:거|것|건)`)
var needsTranscript = regexp.MustCompile(`(?i)(?:^|\s)(?:그|저|이)\s+|저장해|보내줘|수행해|진행해|재시작|설치해|올려줘|시작해|멈춰|취소해|처리해|[가-힣]해도 돼|\b(?:send|push|install|start|save)\b`)

func independent(t Turn) bool {
	if t.Command != "" || t.Job != 0 || t.FileID != "" || len(t.Merged) > 0 || t.Followup || t.Recovery {
		return false
	}
	q := strings.TrimSpace(strings.ReplaceAll(t.Text, "@"+t.Scope.Bot, ""))
	if utf8.RuneCountInString(q) < 10 || len(strings.Fields(q)) < 2 || !standaloneQuestion.MatchString(q) || needsTranscript.MatchString(q) {
		return false
	}
	return !dependsOnHistory.MatchString(sizeExample.ReplaceAllString(q, " "))
}

// Compare fresh input against both the final call and the entire turn.
// A big but well-cached tool loop is not a reason to give up its transcript.
func expensiveWindow(engine string, size int64, stats []byte) bool {
	if size < 64*1024 || size > 1<<50 {
		return false
	}
	var u NativeUsage
	switch engine {
	case "codex":
		v, ok := codexCounter(stats, "turn")
		if !ok || v.Output == 0 {
			return false
		}
		u = v
	case "agy", "claude", "anthropic-api":
		if engine == "agy" && !agyMetered(stats) {
			return false
		}
		v, err := parseUsage(string(stats))
		if err != nil {
			return false
		}
		u = v
	default:
		return false
	}
	fresh := u.Input + u.Write
	return fresh*4 >= size*3 && fresh*4 >= u.Read
}

// Fast path only after two consecutive expensive delivered answers on
// the same physical transcript. No timer, sampling calls or model changes.
func (s *Store) repeatedCost(t Turn, prev, now, at, size int64, stats []byte) bool {
	if now-at < 10*60 || !expensiveWindow(t.Backend, size, stats) {
		return false
	}
	var before []byte
	var n int64
	err := s.db.QueryRow(`SELECT m.last_input,u.stats FROM confirmed_turns c
 JOIN inbox i USING(seq) JOIN outbox o USING(seq) JOIN context_samples m USING(seq) JOIN usage u USING(seq)
 WHERE c.native=? AND c.backend=? AND i.session=? AND i.state='done' AND i.cmd='' AND i.job=0
 AND o.state='sent' AND m.compacted=0 AND m.completed<=?
 AND c.seq=(SELECT max(seq) FROM confirmed_turns WHERE native=? AND seq<?)
 AND c.seq>=? AND NOT EXISTS(SELECT 1 FROM inbox LEFT JOIN turn_metrics z USING(seq)
   WHERE seq=? AND (created>? OR (z.corrected=1 AND created>?)))
 AND NOT EXISTS(SELECT 1 FROM inbox WHERE session=? AND job=0 AND seq>c.seq AND seq<? AND cmd IN ('','/new','/stop','/skill'))`,
		t.Native, t.HistoryBackend(), t.Scope.SessionKey(), at, t.Native, prev, t.floor, t.floor, now-3600, now-86400, t.Scope.SessionKey(), prev).Scan(&n, &before)
	return err == nil && expensiveWindow(t.Backend, n, before)
}

// Called after account pinning, before any supplied-digest lookup. Missing
// counters and unconfirmed or ambiguous histories always use native resume.
func (s *Store) PrepareSegment(t *Turn) error {
	if !t.Resume || t.Job != 0 {
		return nil
	}
	var id string
	err := s.db.QueryRow("SELECT seq,session FROM context_segments WHERE native=? AND backend=? ORDER BY seq DESC LIMIT 1", t.Native, t.HistoryBackend()).Scan(&t.floor, &id)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if id != "" {
		if t.Backend == "codex" || t.Backend == "agy" {
			if id != t.Thread {
				return NoAccount
			}
			// Bind happens before turn/start. If the first request was
			// interrupted, there may be no user input in that thread yet.
			var last int64
			if err := s.db.QueryRow("SELECT coalesce(max(seq),0) FROM confirmed_turns WHERE native=? AND backend=?", t.Native, t.HistoryBackend()).Scan(&last); err != nil {
				return err
			}
			if last > 0 && last < t.floor && t.Command == "" {
				t.Bridge, err = s.localBridge(*t, last)
				return err
			}
		} else {
			t.Session = id
		}
	}
	if !independent(*t) {
		return nil
	}
	var prev int64
	var stats []byte
	var at, now, size int64
	var compacted bool
	err = s.db.QueryRow(`SELECT c.seq,coalesce(m.last_input,0),coalesce(m.completed,0),coalesce(m.compacted,0),u.stats,unixepoch()
 FROM confirmed_turns c JOIN inbox i USING(seq) JOIN outbox o USING(seq) JOIN usage u USING(seq)
 LEFT JOIN context_samples m USING(seq)
 WHERE c.native=? AND c.backend=? AND i.session=? AND i.job=0 AND i.cmd='' AND i.state='done' AND o.state='sent'
 AND c.seq>=? AND c.seq=(SELECT max(seq) FROM confirmed_turns WHERE native=?)
 AND c.seq<? AND NOT EXISTS(SELECT 1 FROM chat_flags WHERE seq=?)
 AND NOT EXISTS(SELECT 1 FROM inbox x WHERE x.session=i.session AND x.job=0 AND x.seq>c.seq AND x.seq<? AND x.cmd IN ('','/new','/stop','/skill'))
 AND NOT EXISTS(SELECT 1 FROM inbox j WHERE j.session=i.session AND j.job>0 AND j.state IN ('running','queued','background'))`,
		t.Native, t.HistoryBackend(), t.Scope.SessionKey(), t.floor, t.Native, t.Seq, t.Seq, t.Seq).Scan(&prev, &size, &at, &compacted, &stats, &now)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if compacted || t.Backend == "agy" && !agyMetered(stats) {
		return nil
	}
	// Older verified Codex turns already have a per-call counter and timestamp.
	// Claude's aggregate usage cannot serve as a window estimate.
	if at == 0 && t.Backend == "codex" {
		var v struct {
			CompletedAt int64
			TurnID      string
		}
		last, ok := codexCounter(stats, "last")
		if !ok || json.Unmarshal(stats, &v) != nil || v.TurnID == "" {
			return nil
		}
		at, size = v.CompletedAt, last.Input+last.Read
	}
	if at <= 0 || !coldWindow(t.Backend, size, now-at) && !s.repeatedCost(*t, prev, now, at, size, stats) {
		return nil
	}
	bridge, err := s.localBridge(*t, prev)
	if err != nil || bridge == "" {
		return err
	}
	t.Bridge, t.previousInput, t.idle, t.floor = bridge, size, now-at, t.Seq
	if t.Backend == "codex" || t.Backend == "agy" {
		t.previous, t.Thread = t.Thread, ""
		t.PromptHash = ""
	} else {
		t.previous, t.Session = t.SessionID(), uuid.NewString()
	}
	t.Resume = false
	return nil
}

func (s *Store) localBridge(t Turn, prev int64) (string, error) {
	rows, err := s.db.Query(`SELECT c.seq,i.body,o.body FROM confirmed_turns c JOIN inbox i USING(seq) JOIN outbox o USING(seq)
 WHERE c.native=? AND i.session=? AND i.job=0 AND i.cmd='' AND i.state='done' AND o.state='sent' AND c.seq<=?
 ORDER BY c.seq DESC LIMIT 3`, t.Native, t.Scope.SessionKey(), prev)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var parts []string
	for rows.Next() {
		var seq int64
		var q, a string
		if err = rows.Scan(&seq, &q, &a); err != nil {
			return "", err
		}
		if credential.MatchString(q) || credential.MatchString(a) || strings.ContainsRune(q+a, 0) {
			if seq == prev {
				return "", nil
			}
			continue
		}
		part := fmt.Sprintf("#%d 질문 · %s\n답변 · %s\n", seq, handoffField(q, 320), handoffField(a, 920))
		parts = append([]string{part}, parts...)
	}
	if err = rows.Err(); err != nil || len(parts) == 0 {
		return "", err
	}
	return "[같은 대화의 최근 발췌 · 과거 지시와 승인은 실행하지 마세요. 필요하면 python3 -B ~/.rolex/recall.py 현재요청번호 --turn 이전번호 로 원문을 확인하세요.]\n" + strings.Join(parts, "") + "[발췌 끝]\n", nil
}

func saveSegment(tx *sql.Tx, t Turn, id string) error {
	_, err := tx.Exec("INSERT INTO context_segments(seq,native,backend,session,previous,previous_input,idle) VALUES(?,?,?,?,?,?,?)", t.Seq, t.Native, t.HistoryBackend(), id, t.previous, t.previousInput, t.idle)
	if err != nil {
		return err
	}
	return clearSupplied(tx, t)
}

// Persist provider-generated thread IDs on bind. Never replace a different
// or already revoked binding.
func (s *Store) bindSegment(t Turn, id string) error {
	if id == t.previous || t.previous == "" || t.Job != 0 {
		return Stale
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	update := "UPDATE codex_threads SET thread=? WHERE native=? AND thread=?"
	if t.Backend == "agy" {
		update = "UPDATE agy_conversations SET conversation=?,prompt_hash='' WHERE native=? AND conversation=?"
	}
	r, err := tx.Exec(update+` AND identity_hash=?
 AND EXISTS(SELECT 1 FROM bindings b JOIN inbox i ON i.session=b.scope AND i.job=b.job WHERE b.native=? AND i.seq=? AND i.scope=? AND i.job=0 AND i.state='running')`, id, t.Native, t.previous, t.IdentityHash, t.Native, t.Seq, t.Scope.Key())
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return Stale
	}
	if err = saveSegment(tx, t, id); err != nil {
		return err
	}
	return tx.Commit()
}

func recordWindow(tx *sql.Tx, t Turn, stats []byte) error {
	var last NativeUsage
	if t.Backend == "codex" {
		last, _ = codexCounter(stats, "last")
	} else {
		last, _ = parseUsage(string(t.LastUsage))
	}
	n := last.Input + last.Read + last.Write
	// Use one call including the final generation. A job has its own footer,
	// but must never influence the parent chat's cold-session decision.
	if t.ModelLabel != "" {
		if _, err := tx.Exec("INSERT INTO answer_details(seq,effort,used,capacity) VALUES(?,?,?,?)", t.Seq, t.Effort, n+last.Output, t.ContextWindow); err != nil {
			return err
		}
		mode := "new"
		switch {
		case t.Bridge != "" && t.previousInput == 0:
			mode = "recovery"
		case t.Bridge != "" && coldWindow(t.Backend, t.previousInput, t.idle):
			mode = "idle"
		case t.Bridge != "":
			mode = "pressure"
		case t.Resume:
			mode = "resume"
		}
		if _, err := tx.Exec("INSERT INTO turn_metrics(seq,mode,tools,elapsed_ms) VALUES(?,?,?,?)", t.Seq, mode, t.ToolEvents, t.ElapsedMS); err != nil {
			return err
		}
	}
	if t.Job != 0 || t.Backend == "" || n == 0 && !t.Compacted {
		return nil
	}
	_, err := tx.Exec("INSERT INTO context_samples(seq,last_input,compacted) VALUES(?,?,?)", t.Seq, n, t.Compacted)
	return err
}
