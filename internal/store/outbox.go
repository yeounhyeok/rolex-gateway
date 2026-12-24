package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"rolex/internal/telegram"
)

// Delivery can only originate from an accepted update, never a historical route.
type Delivery struct {
	Export                     string
	ModelLabel                 string
	Effort                     string
	ContextUsed, ContextWindow int64
	Picker                     bool
	Seq, Source, Job           int64
	ProgressID, RestartAckID   int64
	Scope                      telegram.Scope
	Command, Body              string
}

// TakeDelivery persists the attempt before handing it to a transport. On a crash
// an ambiguous attempt becomes unknown rather than being silently replayed.
func (s *Store) TakeDelivery() (Delivery, error) {
	var d Delivery
	var key string
	tx, e := s.db.Begin()
	if e != nil {
		return d, e
	}
	defer tx.Rollback()
	e = tx.QueryRow(`SELECT i.seq,i.src,i.job,i.scope,i.cmd,o.body,(i.cmd IN ('/model','/backend','/default','/reasoning') AND i.body=''),coalesce(m.label,''),coalesce(f.folder,''),coalesce(o.sent_id,0)
		,coalesce(a.effort,''),coalesce(a.used,0),coalesce(a.capacity,0)
		FROM outbox o JOIN inbox i USING(seq) LEFT JOIN answer_models m USING(seq) LEFT JOIN outgoing f USING(seq) LEFT JOIN answer_details a USING(seq)
		WHERE o.state='pending' ORDER BY o.seq LIMIT 1`).Scan(&d.Seq, &d.Source, &d.Job, &key, &d.Command, &d.Body, &d.Picker, &d.ModelLabel, &d.Export, &d.RestartAckID, &d.Effort, &d.ContextUsed, &d.ContextWindow)
	if e == sql.ErrNoRows {
		return takeProgress(tx)
	}
	if e != nil {
		return d, e
	}
	if json.Unmarshal([]byte(key), &d.Scope) != nil || d.Scope.Chat == 0 || d.Scope.Key() != key {
		return d, telegram.Denied
	}
	if _, e = tx.Exec(`UPDATE outbox SET state='sending' WHERE seq=? AND state='pending'`, d.Seq); e != nil {
		return d, e
	}
	return d, tx.Commit()
}
func (s *Store) CompleteDelivery(d Delivery, id int64, blocked bool) error {
	state := "unknown"
	var sent any
	if blocked {
		state = "blocked"
	} else if id > 0 {
		state = "sent"
		// Only a confirmed initial acknowledgement can request a restart.
		// After the next startup send a new notification, never another restart.
		if d.Command == "/restart" && d.RestartAckID == 0 {
			state = "restart_wait"
		}
		sent = id
	}
	if d.ProgressID > 0 {
		r, e := s.db.Exec(`UPDATE progress SET state=?,sent_id=? WHERE id=? AND seq=? AND state='sending' AND EXISTS(SELECT 1 FROM inbox WHERE seq=? AND scope=? AND src=? AND job=?)`, state, sent, d.ProgressID, d.Seq, d.Seq, d.Scope.Key(), d.Source, d.Job)
		if e != nil {
			return e
		}
		if n, e := r.RowsAffected(); e != nil || n != 1 {
			return Stale
		}
		return nil
	}
	r, e := s.db.Exec(`UPDATE outbox SET state=?,sent_id=? WHERE seq=? AND state='sending' AND EXISTS(SELECT 1 FROM inbox WHERE seq=? AND scope=? AND src=? AND job=?)`, state, sent, d.Seq, d.Seq, d.Scope.Key(), d.Source, d.Job)
	if e != nil {
		return e
	}
	n, e := r.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return Stale
	}
	return nil
}

// AnswerProgress returns only previews confirmed by the transport for this
// exact turn and destination, after the final outbox receipt has committed.
// Keep their IDs for replies already in flight. Restart acknowledgements
// also use the progress table and must not be removed.
func (s *Store) AnswerProgress(d Delivery, final int64) ([]int64, error) {
	if d.ProgressID != 0 || final <= 0 {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT DISTINCT p.sent_id FROM progress p JOIN inbox i USING(seq) JOIN outbox o USING(seq)
 WHERE i.seq=? AND i.scope=? AND i.src=? AND i.job=? AND i.cmd IN ('','/job','/continue','/skill')
 AND o.state='sent' AND o.sent_id=? AND p.state='sent' AND p.sent_id>0
 AND p.sent_id<>i.src AND p.sent_id<>o.sent_id`, d.Seq, d.Scope.Key(), d.Source, d.Job, final)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// Lower priority than all replies. Sample the current running state on pull;
// do not accumulate missed heartbeats or disclose any execution output.
func takeProgress(tx *sql.Tx) (Delivery, error) {
	var d Delivery
	var key string
	var minutes, displayJob int64
	e := tx.QueryRow(`SELECT i.seq,i.src,i.job,CASE WHEN EXISTS(SELECT 1 FROM background b WHERE b.seq=i.seq) THEN i.seq ELSE i.job END,i.scope,(unixepoch()-c.started)/60 FROM job_clock c JOIN inbox i USING(seq) WHERE i.state='running' AND (i.job>0 OR i.cmd='/job') AND c.due<=unixepoch() ORDER BY c.due,c.seq LIMIT 1`).Scan(&d.Seq, &d.Source, &d.Job, &displayJob, &key, &minutes)
	if e != nil {
		return Delivery{}, e
	}
	if json.Unmarshal([]byte(key), &d.Scope) != nil || d.Scope.Key() != key || d.Scope.Chat == 0 {
		return Delivery{}, telegram.Denied
	}
	if _, e = tx.Exec(`UPDATE job_clock SET due=unixepoch()+600 WHERE seq=?`, d.Seq); e != nil {
		return Delivery{}, e
	}
	r, e := tx.Exec(`INSERT INTO progress(seq,state) VALUES(?,'sending')`, d.Seq)
	if e != nil {
		return Delivery{}, e
	}
	d.ProgressID, e = r.LastInsertId()
	if e != nil {
		return Delivery{}, e
	}
	d.Command = "/progress"
	d.Body = fmt.Sprintf("작업 #%d · 진행 중 · 시작 후 %d분이 지났습니다.", displayJob, minutes)
	return d, tx.Commit()
}
func (s *Store) Block(t Turn) error {
	// The native session may already contain a result produced after revocation.
	// Never resume that generation, even if access is later restored.
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	key := t.Scope.Key()
	r, e := tx.Exec(`UPDATE inbox SET state='blocked' WHERE seq=? AND state='running' AND scope=? AND job=?`, t.Seq, key, t.Job)
	if e != nil {
		return e
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return Stale
	}
	r, e = tx.Exec(`DELETE FROM bindings WHERE scope=? AND job=? AND native=?`, t.Scope.SessionKey(), t.Job, t.Native)
	if e != nil {
		return e
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return Stale
	}
	return tx.Commit()
}
