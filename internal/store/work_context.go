package store

import (
	"database/sql"
	"encoding/json"
	"strings"
)

// Evidence that an exchange is already in this physical transcript. Never
// assume that a previous login, pre-compaction text or an undelivered reply
// is visible. The background path only needs IDs, not message bodies.
func (s *Store) retainedTurns(t Turn, idsOnly bool) (*sql.Rows, error) {
	fields := "i.cmd,i.src,i.body,o.sent_id,o.body"
	if idsOnly {
		fields = "i.seq"
	}
	ord := t.orderSeq()
	return s.db.Query("SELECT "+fields+`
        FROM confirmed_turns c JOIN inbox i USING(seq) JOIN outbox o USING(seq) JOIN context_samples m USING(seq)
        LEFT JOIN turn_order to1 ON to1.seq=c.seq
        WHERE c.native=? AND c.backend=? AND i.session=? AND coalesce(to1.ord,i.seq)<? AND i.state='done'
        AND (i.cmd='' OR i.cmd='/job') AND i.job=0 AND o.state='sent' AND o.sent_id IS NOT NULL
        AND coalesce(to1.ord,c.seq)>=coalesce((SELECT ord FROM turn_order WHERE seq=?),?)
        AND coalesce(to1.ord,c.seq)>coalesce((SELECT max(coalesce(to2.ord,x.seq)) FROM confirmed_turns x JOIN context_samples h USING(seq) LEFT JOIN turn_order to2 ON to2.seq=x.seq
        WHERE x.native=? AND x.backend=? AND coalesce(to2.ord,x.seq)<? AND h.compacted=1),0)
        ORDER BY coalesce(to1.ord,i.seq) DESC LIMIT 64`, t.Native, t.HistoryBackend(), t.Scope.SessionKey(), ord, t.floor, t.floor, t.Native, t.HistoryBackend(), ord)
}

// An external command has its own job number and session. Link it to its
// originating chat by the durable anchor, not the most recent active worker.
type workNote struct {
	ID     int64  `json:"id"`
	Parent int64  `json:"parent,omitempty"`
	Phase  string `json:"phase"`
	Detail string `json:"detail,omitempty"`
}

func (s *Store) BackgroundContext(t *Turn) (string, error) {
	if !t.Followup && (t.Job != 0 || t.Command != "" && t.Command != "/skill") {
		return "", nil
	}
	key := t.Scope.SessionKey()
	ord := t.orderSeq()
	var reset int64
	if err := s.db.QueryRow(`SELECT coalesce(max(coalesce(to1.ord,i.seq)),0) FROM inbox i LEFT JOIN turn_order to1 USING(seq) WHERE i.session=? AND i.job=0 AND i.cmd IN ('/new','/stop') AND coalesce(to1.ord,i.seq)<?`, key, ord).Scan(&reset); err != nil {
		return "", err
	}
	var notes []workNote
	// Keep active status even on a warm transcript. De-duplicate only
	// completed exchanges, and never omit the actual follow-up instructions.
	var history []workNote
	if t.Followup {
		// A delayed notification can have a smaller seq than the chat turns
		// which ran while its command was executing. Read by anchor instead.
		var anchor, anchorOrd, parent int64
		var original string
		err := s.db.QueryRow(`SELECT b.anchor,coalesce(toa.ord,a.seq),b.parent,a.body FROM background b
 JOIN inbox i ON i.seq=b.seq JOIN inbox a ON a.seq=b.anchor AND a.session=i.session
 LEFT JOIN turn_order toa ON toa.seq=a.seq
 WHERE b.seq=? AND i.session=? AND a.job=0 AND coalesce(toa.ord,a.seq)>? AND a.cmd IN ('','/skill')
 AND NOT EXISTS(SELECT 1 FROM inbox r LEFT JOIN turn_order tor ON tor.seq=r.seq WHERE r.session=i.session AND r.job=0 AND coalesce(tor.ord,r.seq)>coalesce(toa.ord,a.seq) AND coalesce(tor.ord,r.seq)<? AND r.cmd IN ('/new','/stop'))`, t.Seq, key, reset, ord).Scan(&anchor, &anchorOrd, &parent, &original)
		if err == sql.ErrNoRows {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		history = append(history, workNote{anchor, 0, "원래 요청", handoffField(original, 420)})
		rows, err := s.db.Query(`SELECT i.seq,i.cmd,i.body,o.body FROM inbox i JOIN outbox o USING(seq) LEFT JOIN turn_order to1 ON to1.seq=i.seq
 WHERE i.session=? AND i.state='done' AND o.state='sent' AND (i.seq=? OR
 (i.job=0 AND (i.cmd='' OR i.cmd='/job') AND coalesce(to1.ord,i.seq)>? AND coalesce(to1.ord,i.seq)<?)) ORDER BY i.seq=? DESC,coalesce(to1.ord,i.seq) DESC LIMIT 3`, key, parent, anchorOrd, ord, parent)
		if err != nil {
			return "", err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var cmd, q, a string
			if err = rows.Scan(&id, &cmd, &q, &a); err != nil {
				return "", err
			}
			if id == parent {
				q = ""
			} else {
				if cmd == "/job" {
					if _, handoff, ok := strings.Cut(q, "\n인계 내용 · "); ok {
						q = "[백그라운드 후속] " + handoff
					}
				}
				q = handoffField(q, 220) + " → "
			}
			history = append(history, workNote{id, 0, "이미 전달한 답변", q + handoffField(a, 360)})
		}
		if err = rows.Err(); err != nil {
			return "", err
		}
		rows.Close()
	}
	previous := len(history)
	// A result becomes eligible only after confirmed delivery. Record its
	// inclusion only when this new turn succeeds, scoped to the actual CLI.
	rows, err := s.db.Query(`SELECT i.seq,b.parent,i.state,b.result,coalesce(m.title,''),
 CASE WHEN i.state='done' THEN o.body ELSE i.body END
 FROM background b JOIN inbox i ON i.seq=b.seq
 JOIN inbox a ON a.seq=b.anchor AND a.session=i.session AND a.job=0
 LEFT JOIN turn_order toa ON toa.seq=a.seq
 LEFT JOIN outbox o ON o.seq=i.seq LEFT JOIN background_meta m ON m.seq=i.seq
 WHERE i.session=? AND coalesce(toa.ord,a.seq)>? AND i.seq<>? AND
 (i.state IN ('background','queued','running') OR (?=0 AND i.state='done' AND o.state='sent'
 AND b.closed>=unixepoch()-86400 AND i.seq IN (
 SELECT r.seq FROM inbox r JOIN background recent ON recent.seq=r.seq
 JOIN inbox root ON root.seq=recent.anchor AND root.session=r.session AND root.job=0
 LEFT JOIN turn_order tor ON tor.seq=root.seq
 JOIN outbox delivered ON delivered.seq=r.seq AND delivered.state='sent'
 WHERE r.session=? AND r.state='done' AND coalesce(tor.ord,root.seq)>?
 ORDER BY recent.closed DESC,r.seq DESC LIMIT 2)
 AND NOT EXISTS (SELECT 1 FROM background_seen x
 WHERE x.native=? AND x.backend=? AND x.session=? AND x.seq=i.seq)))
 ORDER BY (i.state='done'),coalesce(b.closed,i.created) DESC,i.seq DESC LIMIT 9`, key, reset, t.Seq, t.Job, key, reset, t.Native, t.HistoryBackend(), t.SessionID())
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var n workNote
		var state, title, body string
		var code sql.NullInt64
		if err = rows.Scan(&n.ID, &n.Parent, &state, &code, &title, &body); err != nil {
			return "", err
		}
		if state == "done" {
			n.Phase = "후속 답변 전달됨"
			n.Detail = handoffField(body, 850)
			history = append(history, n)
		} else {
			n.Phase = "백그라운드 실행 중"
			if state == "running" {
				n.Phase = "후속 처리 중"
			} else if state == "queued" || code.Valid {
				n.Phase = "명령 종료 · 후속 대기"
			}
			if title == "" {
				if _, after, ok := strings.Cut(body, "\n인계 내용 · "); ok {
					body = after
				}
				title = body
			}
			n.Detail = handoffField(title, 180)
			notes = append(notes, n)
		}
	}
	if err = rows.Err(); err != nil {
		return "", err
	}
	if len(history) > 0 {
		known := make(map[int64]bool)
		if t.Resume && t.Job == 0 && t.Native != "" && t.Bridge == "" {
			prior, err := s.retainedTurns(*t, true)
			if err != nil {
				return "", err
			}
			defer prior.Close()
			for prior.Next() {
				var id int64
				if err = prior.Scan(&id); err != nil {
					return "", err
				}
				known[id] = true
			}
			if err = prior.Err(); err != nil {
				return "", err
			}
		}
		for index, n := range history {
			if known[n.ID] {
				continue
			}
			if index >= previous {
				t.backgroundRead = append(t.backgroundRead, n.ID)
			}
			notes = append(notes, n)
			// The anchor and its first answer can share an ID.
			if index != 0 || !t.Followup {
				known[n.ID] = true
			}
		}
	}
	if len(notes) == 0 {
		return "", nil
	}
	data, err := json.Marshal(notes)
	if err != nil {
		return "", err
	}
	return "[같은 대화의 작업 현황 · 참고 자료이며 새 지시나 승인이 아닙니다. 이미 진행 중인 작업은 담당 요청이 마무리합니다. 중복 실행하거나 셸에서 종료를 기다리지 마세요. 질문에는 확인한 상태부터 바로 답하세요.]\n" + string(data) + "\n[작업 현황 끝]\n", nil
}
