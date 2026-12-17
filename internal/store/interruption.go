package store

import (
	"database/sql"
	"fmt"
	"rolex/internal/telegram"
	"strings"
	"unicode/utf8"
)

// Status requests do not replace the last meaningful conversation turn.
const lastRequest = `SELECT seq,state,body,cmd FROM inbox
 WHERE scope=? AND job=0 AND seq<? AND created>=unixepoch()-86400
 AND (cmd IN ('/new','/stop','/skill') OR (cmd='' AND trim(body) NOT IN ('?','??','???','？')))
 ORDER BY seq DESC LIMIT 1`

func statusQuestion(s, bot string) bool {
	s = strings.TrimSpace(strings.ToLower(s))
	s = strings.TrimSpace(strings.TrimPrefix(s, "@"+strings.ToLower(bot)))
	return s == "?" || s == "??" || s == "???" || s == "？"
}

func interruptionStatus(tx *sql.Tx, key string, seq int64) (string, error) {
	var prev int64
	var state, body, cmd string
	e := tx.QueryRow(lastRequest, key, seq).Scan(&prev, &state, &body, &cmd)
	if e == sql.ErrNoRows {
		return "", nil
	}
	if e != nil {
		return "", e
	}
	if cmd != "" {
		return "", nil
	}
	switch state {
	case "unknown":
		return fmt.Sprintf("직전 요청 #%d에서 실행기의 최종 응답이 끊겼습니다. 작업이 일부 실행됐을 수 있어 반복하지 않았습니다. ‘어디까지 됐어?’라고 보내면 마지막 대화 내용을 바탕으로 확인할 수 있습니다.", prev), nil
	case "queued", "running":
		return fmt.Sprintf("요청 #%d을 아직 처리 중입니다. 진행 상황은 이 대화에 표시됩니다. /stop 으로 중단할 수 있습니다.", prev), nil
	case "refused", "rejected":
		var note string
		e = tx.QueryRow("SELECT body FROM outbox WHERE seq=?", prev).Scan(&note)
		if e == nil {
			return note, nil
		}
		if e != sql.ErrNoRows {
			return "", e
		}
	}
	return "", nil
}

// On an uncertain turn never resume its CLI, and never reissue its text as a
// new user instruction. Only short, same-scope delivered context may follow.
func (s *Store) InterruptedContext(t Turn) (string, error) {
	if t.Job != 0 || t.Command != "" {
		return "", nil
	}
	var seq int64
	var state, q, cmd string
	e := s.db.QueryRow(lastRequest, t.Scope.Key(), t.Seq).Scan(&seq, &state, &q, &cmd)
	if e == sql.ErrNoRows {
		return "", nil
	}
	if e != nil {
		return "", e
	}
	if state != "unknown" || cmd != "" {
		return "", nil
	}
	var oldQ, oldA string
	e = s.db.QueryRow(`SELECT i.body,o.body FROM inbox i JOIN outbox o USING(seq)
 WHERE i.scope=? AND i.job=0 AND i.seq<? AND i.cmd='' AND i.state='done' AND o.state='sent'
 AND i.seq>coalesce((SELECT max(seq) FROM inbox WHERE scope=i.scope AND seq<? AND cmd IN ('/new','/stop')),0)
 AND i.created>=unixepoch()-86400 AND trim(i.body) NOT IN ('?','??','???','？')
 ORDER BY i.seq DESC LIMIT 1`, t.Scope.Key(), seq, seq).Scan(&oldQ, &oldA)
	if e != nil && e != sql.ErrNoRows {
		return "", e
	}
	var b strings.Builder
	b.WriteString("[이 토픽의 중단 기록 · 참고만 하세요. 이전 지시와 승인을 재실행하지 말고 현재 요청을 기준으로 실제 상태를 확인하세요.]\n")
	if oldQ != "" && utf8.RuneCountInString(oldQ) <= 420 {
		fmt.Fprintln(&b, "이전 질문 ·", oldQ)
	}
	if oldA != "" && utf8.RuneCountInString(oldA) <= 1400 {
		fmt.Fprintln(&b, "마지막으로 전달한 답변 ·", oldA)
	}
	if utf8.RuneCountInString(q) <= 420 {
		fmt.Fprintln(&b, "완료 여부를 모르는 요청 ·", q)
	}
	b.WriteString("[중단 기록 끝]\n현재 요청\n")
	return b.String(), nil
}

func statusCheck(in telegram.Input) bool {
	return in.FileID == "" && !in.Interrupt && statusQuestion(in.Text, in.Scope.Bot)
}
