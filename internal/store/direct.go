package store

import (
	"database/sql"
	"rolex/internal/telegram"
)

func (s *Store) Seen(bot string, uid int64) (bool, error) {
	var ok bool
	e := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM inbox WHERE bot=? AND uid=?)", bot, uid).Scan(&ok)
	return ok, e
}

// Live placeholders are sent before the final outbox row exists.
func (s *Store) TrackLive(seq, mid int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("INSERT INTO progress(seq,state,sent_id) VALUES(?,'sent',?)", seq, mid); err != nil {
		return err
	}
	// A confirmed, editable preview replaces this turn's periodic job
	// notifications. If sending the preview failed, the clock stays intact.
	if _, err = tx.Exec("DELETE FROM job_clock WHERE seq=?", seq); err != nil {
		return err
	}
	return tx.Commit()
}

// RetireLive keeps the message binding for replies already on their way,
// but removes a confirmed deletion from the final cleanup set.
func (s *Store) RetireLive(seq, mid int64) error {
	_, err := s.db.Exec("UPDATE progress SET state='retired' WHERE seq=? AND sent_id=? AND state='sent'", seq, mid)
	return err
}

func (s *Store) Notice(in telegram.Input, body string) error {
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	r, e := tx.Exec("INSERT INTO inbox(bot,uid,scope,session,cmd,body,src,state) VALUES(?,?,?,?,'/help','',?,'done') ON CONFLICT(bot,uid) DO NOTHING", in.Scope.Bot, in.UpdateID, in.Scope.Key(), in.Scope.SessionKey(), in.MessageID)
	if e != nil {
		return e
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return nil
	}
	id, e := r.LastInsertId()
	if e != nil {
		return e
	}
	if e = answer(tx, id, body); e != nil {
		return e
	}
	return tx.Commit()
}
func (s *Store) KnownReply(in telegram.Input) (bool, error) {
	var seq int64
	e := s.db.QueryRow("SELECT i.seq FROM inbox i JOIN (SELECT seq,sent_id FROM outbox UNION ALL SELECT seq,sent_id FROM progress) o USING(seq) WHERE i.session=? AND o.sent_id=? LIMIT 1", in.Scope.SessionKey(), in.ReplyID).Scan(&seq)
	if e == sql.ErrNoRows {
		return false, nil
	}
	return e == nil, e
}

// A replay after switching consumers must never promote an already routed Hermes update.
func (s *Store) ResearchSeen(id int64) (bool, error) {
	var ok bool
	err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM research_queue WHERE uid=?)", id).Scan(&ok)
	return ok, err
}

// Only the serialized Telegram intake calls this. Bound autonomous chains
// across senders and restarts, even when two bots keep tagging each other.
// A chain is only consecutive peer turns that are recent and have no human
// line in the topic after them; a peer report hours later is a new turn.
func (s *Store) BotTurnAllowed(scope telegram.Scope, peers map[int64]bool) (bool, error) {
	if !peers[scope.Sender] || scope.Kind != "topic" {
		return false, nil
	}
	rows, err := s.db.Query(`SELECT json_extract(i.scope,'$.Sender'),unixepoch()-i.created,EXISTS(SELECT 1 FROM topic_lines t
	WHERE t.chat=? AND t.thread=? AND t.stamp>i.created AND t.speaker<>'ROLEX' AND t.speaker NOT LIKE '봇 %') FROM inbox i
	WHERE i.bot=? AND json_extract(nullif(i.scope,''),'$.Chat')=? AND json_extract(nullif(i.scope,''),'$.Thread')=?
	ORDER BY i.seq DESC LIMIT 3`, scope.Chat, scope.Thread, scope.Bot, scope.Chat, scope.Thread)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var id, age int64
		var human bool
		if err = rows.Scan(&id, &age, &human); err != nil {
			return false, err
		}
		if !peers[id] {
			break
		}
		if age < 8 || id == scope.Sender && age < 25 {
			return false, nil
		}
		if human || age > botChainWindow {
			break
		}
		count++
	}
	return count < 3, rows.Err()
}

// Peer turns older than this no longer belong to the current exchange.
const botChainWindow = 30 * 60

const RestartMessage = "🟢 ROLEX 시스템 · 재시작 완료\n텔레그램 수신 정상 · 대화 유지"

// Only acknowledgements from a previous process are ready. Keep both the
// receipt and the new completion message replyable. Return true when a
// requested restart already has a destination, to suppress a second DM.
func (s *Store) ConfirmRestart() (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	const ready = "state='restart_ready' AND sent_id>0 AND seq IN (SELECT seq FROM inbox WHERE cmd='/restart')"
	if _, err = tx.Exec("INSERT INTO progress(seq,state,sent_id) SELECT seq,'sent',sent_id FROM outbox WHERE " + ready); err != nil {
		return false, err
	}
	if _, err = tx.Exec("UPDATE outbox SET state='pending',body=? WHERE "+ready, RestartMessage); err != nil {
		return false, err
	}
	var requested bool
	err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM outbox JOIN inbox USING(seq)
	 WHERE cmd='/restart' AND outbox.sent_id>0 AND outbox.state='pending')`).Scan(&requested)
	if err != nil {
		return false, err
	}
	return requested, tx.Commit()
}

// Independent background units survive a gateway restart. Their completion
// records will be reconciled by the next process if they finish meanwhile.
func (s *Store) RestartIdle() (bool, error) {
	var idle bool
	err := s.db.QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM inbox WHERE state IN ('running','queued'))
        AND NOT EXISTS(SELECT 1 FROM outbox WHERE state IN ('pending','sending','restart_ready'))`).Scan(&idle)
	return idle, err
}
