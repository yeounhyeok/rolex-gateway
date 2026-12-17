package store

import "errors"

// Ignore retains no sender, destination, message, or command. Use the same
// unique key as Accept so a later ACL change cannot resurrect this update.
func (s *Store) Ignore(bot string, uid int64) (Action, error) {
	if bot == "" || uid < 0 {
		return Action{}, errors.New("unidentified update")
	}
	r, e := s.db.Exec(`INSERT INTO inbox(bot,uid,scope,cmd,body,src,state) VALUES(?,?,'','','',0,'ignored') ON CONFLICT(bot,uid) DO NOTHING`, bot, uid)
	if e != nil {
		return Action{}, e
	}
	n, e := r.RowsAffected()
	if e != nil {
		return Action{}, e
	}
	return Action{Ignored: true, Duplicate: n == 0}, nil
}
