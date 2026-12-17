package store

import (
	"database/sql"
	"errors"
)

// Bad context requests have not reached the CLI. Preserve the old binding.
func (s *Store) Reject(t Turn) error {
	return s.reject(t, "자료를 불러오지 못했습니다. 허용된 스킬과 섹션명 또는 프로필 설정을 확인해 주세요.")
}
func (s *Store) AccountUnavailable(t Turn) error {
	return s.reject(t, "연결한 계정을 확인하지 못해 실행을 보류했습니다. 다른 계정으로 넘기지 않았습니다.")
}
func (s *Store) reject(t Turn, msg string) error {
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	r, e := tx.Exec(`UPDATE inbox SET state='rejected' WHERE seq=? AND scope=? AND job=? AND state='running'`, t.Seq, t.Scope.Key(), t.Job)
	if e != nil {
		return e
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return Stale
	}
	if e = answer(tx, t.Seq, msg); e != nil {
		return e
	}
	return tx.Commit()
}

// Supplied records only confirmed turns, not attempted or cancelled sends.
func (s *Store) Supplied(t Turn, name, digest string) (bool, error) {
	var found string
	err := s.db.QueryRow(`SELECT digest FROM supplied JOIN bindings USING(native) WHERE native=? AND scope=? AND job=? AND name=?`, t.Native, t.Scope.Key(), t.Job, name).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && found == digest, err
}
