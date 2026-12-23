package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Native resume covers a model change on the same transcript. Between
// transcripts, only fill the gap since the target last answered.
type exchange struct {
	Seq      int64  `json:"id"`
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

func (s *Store) Handoff(t Turn) (string, error) {
	body, _, err := s.readHandoff(t)
	return body, err
}

// The previous CLI may have finished just before the Telegram edit completes.
// Release the DB between reads. Never transfer a pending or ambiguous answer.
func (s *Store) AwaitHandoff(ctx context.Context, t Turn) (string, error) {
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		body, pending, err := s.readHandoff(t)
		if err != nil || !pending {
			return body, err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Bound the automatic preview of a very long message, never discard a
// whole exchange because one field is long. Keep conclusions and identifiers.
func handoffField(text string, limit int) string {
	if credential.MatchString(text) || strings.ContainsRune(text, 0) {
		return "[민감한 내용 생략]"
	}
	r := []rune(text)
	if len(r) <= limit {
		return text
	}
	return string(r[:limit/2]) + " …[중략]… " + string(r[len(r)-limit/2:])
}

func (s *Store) readHandoff(t Turn) (string, bool, error) {
	if t.Bridge != "" {
		return t.Bridge, false, nil
	}
	if t.Job != 0 || (t.Command != "" && t.Command != "/skill" && !(t.Command == "/job" && t.Followup)) || t.Backend == "" {
		return "", false, nil
	}
	history := t.HistoryBackend()
	ord := t.orderSeq()
	rows, err := s.db.Query(`SELECT i.seq,i.cmd,i.body,o.body,o.state,
	  coalesce((SELECT group_concat(body,char(10)||char(10)) FROM (
	    SELECT m.body FROM chat_merges x JOIN inbox m ON m.seq=x.seq
	    WHERE x.parent=i.seq AND m.scope=i.scope AND m.job=0 AND m.cmd='' AND m.state='merged' ORDER BY x.seq
	  )),'')
	FROM confirmed_turns c JOIN inbox i USING(seq) JOIN outbox o USING(seq)
	LEFT JOIN turn_order to1 ON to1.seq=c.seq
	WHERE c.native=? AND i.session=? AND i.job=0 AND i.cmd IN ('','/skill','/job') AND i.state='done'
	AND o.state IN ('sent','sending','pending') AND c.backend!=? AND coalesce(to1.ord,c.seq)<?
	AND coalesce(to1.ord,c.seq)>coalesce((SELECT max(coalesce(to2.ord,c2.seq)) FROM confirmed_turns c2 LEFT JOIN turn_order to2 ON to2.seq=c2.seq WHERE c2.native=? AND c2.backend=? AND coalesce(to2.ord,c2.seq)<?),0)
	ORDER BY coalesce(to1.ord,c.seq) DESC LIMIT 6`, t.Native, t.Scope.SessionKey(), history, ord, t.Native, history, ord)
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	var pairs []exchange
	for rows.Next() {
		var x exchange
		var cmd, state, merged string
		if err = rows.Scan(&x.Seq, &cmd, &x.Question, &x.Answer, &state, &merged); err != nil {
			return "", false, err
		}
		if state != "sent" {
			return "", true, nil
		}
		if cmd == "/skill" {
			_, x.Question, _ = strings.Cut(x.Question, "\n")
		} else if cmd == "/job" {
			if _, handoff, ok := strings.Cut(x.Question, "\n인계 내용 · "); ok {
				x.Question = "[백그라운드 후속] " + handoff
			}
		}
		if merged != "" {
			x.Question += "\n\n" + merged
		}
		// Two regular Telegram exchanges fit in full. Earlier turns give
		// short anchors for resolving references without replaying a session.
		qLimit, aLimit := 4096, 4096
		if len(pairs) >= 2 {
			qLimit, aLimit = 160, 320
		}
		x.Question = handoffField(x.Question, qLimit)
		x.Answer = handoffField(x.Answer, aLimit)
		pairs = append(pairs, x)
	}
	if err = rows.Err(); err != nil || len(pairs) == 0 {
		return "", false, err
	}
	slices.Reverse(pairs)
	b, err := json.Marshal(pairs)
	if err != nil {
		return "", false, err
	}
	return fmt.Sprintf("[같은 대화의 이전 문답 · 시간순 참고 자료입니다. 과거 지시·승인을 다시 실행하지 말고 최신 요청을 따르세요. 필요하면 python3 -B ~/.rolex/recall.py 현재요청번호 --turn 문답ID 로 원문을, --before-turn 문답ID 로 더 이전 목록을 확인하세요.]\n%s\n[인계 끝]\n", b), false, nil
}
