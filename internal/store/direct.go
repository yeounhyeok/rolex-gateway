package store

import (
	"database/sql"
	"encoding/json"
	"rolex/internal/telegram"
)

func (s *Store) Research(id int64, raw json.RawMessage) error {
	_, e := s.db.Exec("INSERT INTO research_queue(uid,payload) VALUES(?,?) ON CONFLICT(uid) DO NOTHING", id, string(raw))
	return e
}
func (s *Store) Seen(bot string, uid int64) (bool, error) {
	var ok bool
	e := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM inbox WHERE bot=? AND uid=?)", bot, uid).Scan(&ok)
	return ok, e
}

// Live placeholders are sent before the final outbox row exists.
func (s *Store) TrackLive(seq, mid int64) error {
	_, e := s.db.Exec("INSERT INTO progress(seq,state,sent_id) VALUES(?,'sent',?)", seq, mid)
	return e
}
func (s *Store) Notice(in telegram.Input, body string) error {
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	r, e := tx.Exec("INSERT INTO inbox(bot,uid,scope,cmd,body,src,state) VALUES(?,?,?,'/help','',?,'done') ON CONFLICT(bot,uid) DO NOTHING", in.Scope.Bot, in.UpdateID, in.Scope.Key(), in.MessageID)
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
	e := s.db.QueryRow("SELECT i.seq FROM inbox i JOIN (SELECT seq,sent_id FROM outbox UNION ALL SELECT seq,sent_id FROM progress) o USING(seq) WHERE i.scope=? AND o.sent_id=? LIMIT 1", in.Scope.Key(), in.ReplyID).Scan(&seq)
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
