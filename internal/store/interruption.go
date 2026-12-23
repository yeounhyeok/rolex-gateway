package store

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Status requests do not replace the last meaningful conversation turn.
const lastRequest = `SELECT i.seq,i.state,i.body,i.cmd FROM inbox i LEFT JOIN turn_order to1 USING(seq)
 WHERE i.session=? AND i.job=0 AND coalesce(to1.ord,i.seq)<? AND i.created>=unixepoch()-86400
 AND (i.cmd IN ('/new','/stop','/skill') OR (i.cmd='/job' AND i.state<>'background') OR (i.cmd='' AND i.state!='merged' AND trim(i.body) NOT IN ('?','??','???','？')))
 ORDER BY coalesce(to1.ord,i.seq) DESC LIMIT 1`

func interruptionStatus(tx *sql.Tx, key string, seq int64) (string, error) {
	var prev int64
	var state, body, cmd string
	e := tx.QueryRow(`SELECT i.seq,i.state,i.body,i.cmd FROM inbox i LEFT JOIN turn_order to1 USING(seq)
 WHERE i.session=? AND i.job=0 AND i.seq<? AND i.created>=unixepoch()-86400
 AND (i.cmd IN ('/new','/stop','/skill') OR (i.cmd='/job' AND i.state<>'background') OR (i.cmd='' AND i.state!='merged' AND trim(i.body) NOT IN ('?','??','???','？')))
 ORDER BY coalesce(to1.ord,i.seq) DESC LIMIT 1`, key, seq).Scan(&prev, &state, &body, &cmd)
	if e == sql.ErrNoRows {
		return "", nil
	}
	if e != nil {
		return "", e
	}
	if cmd != "" && cmd != "/job" {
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
	ord := t.orderSeq()
	e := s.db.QueryRow(lastRequest, t.Scope.SessionKey(), ord).Scan(&seq, &state, &q, &cmd)
	if e == sql.ErrNoRows {
		return "", nil
	}
	if e != nil {
		return "", e
	}
	if state == "redirected" && cmd == "" {
		return s.redirectedContext(t)
	}
	if state != "unknown" || (cmd != "" && cmd != "/job") {
		return "", nil
	}
	if cmd == "/job" {
		if _, handoff, ok := strings.Cut(q, "\n인계 내용 · "); ok {
			q = "[백그라운드 후속] " + handoff
		}
	}
	var oldQ, oldA string
	e = s.db.QueryRow(`SELECT i.cmd,i.body,o.body FROM inbox i JOIN outbox o USING(seq) LEFT JOIN turn_order to1 USING(seq)
 WHERE i.session=? AND i.job=0 AND coalesce(to1.ord,i.seq)<coalesce((SELECT ord FROM turn_order WHERE seq=?),?) AND (i.cmd='' OR (i.cmd='/job' AND i.state='done')) AND i.state='done' AND o.state='sent'
 AND coalesce(to1.ord,i.seq)>coalesce((SELECT max(coalesce(to2.ord,r.seq)) FROM inbox r LEFT JOIN turn_order to2 ON to2.seq=r.seq WHERE r.session=i.session AND coalesce(to2.ord,r.seq)<coalesce((SELECT ord FROM turn_order WHERE seq=?),?) AND r.cmd IN ('/new','/stop')),0)
 AND i.created>=unixepoch()-86400 AND trim(i.body) NOT IN ('?','??','???','？')
 ORDER BY coalesce(to1.ord,i.seq) DESC LIMIT 1`, t.Scope.SessionKey(), seq, seq, seq, seq).Scan(&cmd, &oldQ, &oldA)
	if e != nil && e != sql.ErrNoRows {
		return "", e
	}
	if cmd == "/job" {
		if _, handoff, ok := strings.Cut(oldQ, "\n인계 내용 · "); ok {
			oldQ = "[백그라운드 후속] " + handoff
		}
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

// The old process may have stopped before recording even its first input.
// Include the contiguous interrupted user messages, never intermediate
// assistant output or a previous execution approval. A model selection does
// not end the chat. Explicit stops, new chats and skill commands still do.
func (s *Store) redirectedContext(t Turn) (string, error) {
	rows, err := s.db.Query(`SELECT i.state,i.body FROM inbox i LEFT JOIN turn_order to1 USING(seq) WHERE i.session=? AND i.job=0 AND (i.cmd IN ('','/new','/stop','/skill') OR (i.cmd='/job' AND i.state<>'background')) AND coalesce(to1.ord,i.seq)<?
		AND i.created>=unixepoch()-86400 ORDER BY coalesce(to1.ord,i.seq) DESC LIMIT 12`, t.Scope.SessionKey(), t.orderSeq())
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var parts []string
	size, confirmed := 0, 0
	for rows.Next() {
		var state, body string
		if err = rows.Scan(&state, &body); err != nil {
			return "", err
		}
		if state != "redirected" && state != "merged" {
			break
		}
		body = handoffField(body, 4096)
		size += utf8.RuneCountInString(body)
		if size > 6000 && confirmed > 0 {
			break
		}
		parts = append(parts, body)
		if state == "redirected" {
			confirmed = len(parts)
		}
	}
	parts = parts[:confirmed]
	if err = rows.Err(); err != nil || len(parts) == 0 {
		return "", err
	}
	slices.Reverse(parts)
	return "[작성 중 받은 추가 메시지 · 앞선 요청]\n" + strings.Join(parts, "\n") + "\n[최신 메시지를 우선하고 관련 작업을 이어가세요. 이미 실행한 변경은 상태부터 확인하고 중복 실행하지 마세요.]\n", nil
}
