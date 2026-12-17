package store

// No native binding, personal context, or model request on the local action path.
func (s *Store) LocalReady(t Turn) bool {
	var n int
	return s.db.QueryRow(`SELECT count(*) FROM inbox WHERE seq=? AND scope=? AND cmd='/approve' AND state='running' AND body=? AND created BETWEEN unixepoch()-300 AND unixepoch()`, t.Seq, t.Scope.Key(), t.Text).Scan(&n) == nil && n == 1
}
func (s *Store) FinishLocal(t Turn, reply string) error { return s.FinishNote(t, reply, nil, 0) }

// NoteDigest returns a capability only for a confirmed write in this exact DM.
func (s *Store) NoteDigest(t Turn, id int64) []byte {
	var digest []byte
	if t.Scope.Kind != "dm" || id <= 0 || id >= t.Seq {
		return nil
	}
	err := s.db.QueryRow(`SELECT n.digest FROM note_versions n JOIN inbox i USING(seq) JOIN outbox o USING(seq) WHERE n.seq=? AND i.scope=? AND i.cmd='/approve' AND i.state='done' AND o.state='sent'`, id, t.Scope.Key()).Scan(&digest)
	if err != nil {
		return nil
	}
	return digest
}
func (s *Store) FinishNote(t Turn, reply string, digest []byte, parent int64) error {
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	state := "done"
	if reply == "" {
		state = "blocked"
	}
	r, e := tx.Exec(`UPDATE inbox SET state=? WHERE seq=? AND scope=? AND cmd='/approve' AND state='running'`, state, t.Seq, t.Scope.Key())
	if e != nil {
		return e
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return Stale
	}
	if reply != "" && digest != nil {
		if _, e = tx.Exec(`INSERT INTO note_versions(seq,digest,parent) VALUES(?,?,NULLIF(?,0))`, t.Seq, digest, parent); e != nil {
			return e
		}
	}
	if reply != "" {
		if e = answer(tx, t.Seq, reply); e != nil {
			return e
		}
	}
	return tx.Commit()
}
