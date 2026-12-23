package store

import (
	"database/sql"
	"encoding/json"
	"rolex/internal/telegram"
	"strings"
)

func sessionKeyFor(raw string) string {
	if raw == "" {
		return ""
	}
	var s telegram.Scope
	if json.Unmarshal([]byte(raw), &s) != nil || s.Key() != raw {
		return raw
	}
	return s.SessionKey()
}

// migrateSessionColumn ensures older databases have inbox.session before the
// embedded schema creates indexes over that column.
func (s *Store) migrateSessionColumn() error {
	var exists int
	if err := s.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='inbox'").Scan(&exists); err != nil || exists == 0 {
		return err
	}
	rows, err := s.db.Query("PRAGMA table_info(inbox)")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt sql.NullString
		if err = rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == "session" {
			return nil
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}
	_, err = s.db.Exec("ALTER TABLE inbox ADD COLUMN session TEXT NOT NULL DEFAULT ''")
	return err
}

// migrateSession backfills inbox.session, switches the serial running index to
// (session,job), and normalizes research-owner topic rows so existing model
// choices, numbered jobs, and receipts carry over into the shared session.
// Existing job=0 bindings are intentionally left intact to preserve foreign
// keys from confirmed_turns and turn_account; new turns open a shared session.
func (s *Store) migrateSession() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// 1. Backfill inbox.session where empty.
	type seqScope struct {
		seq int64
		key string
	}
	var pending []seqScope
	rows, err := tx.Query("SELECT seq, scope FROM inbox WHERE session=''")
	if err != nil {
		return err
	}
	for rows.Next() {
		var x seqScope
		if err = rows.Scan(&x.seq, &x.key); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, x)
	}
	if err = rows.Close(); err != nil {
		return err
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if len(pending) > 0 {
		stmt, err := tx.Prepare("UPDATE inbox SET session=? WHERE seq=?")
		if err != nil {
			return err
		}
		for _, x := range pending {
			if _, err = stmt.Exec(sessionKeyFor(x.key), x.seq); err != nil {
				stmt.Close()
				return err
			}
		}
		stmt.Close()
	}

	// 2. Ensure the serial index enforces one running turn per (session, job).
	var serialSQL sql.NullString
	if err = tx.QueryRow("SELECT sql FROM sqlite_master WHERE type='index' AND name='serial'").Scan(&serialSQL); err != nil && err != sql.ErrNoRows {
		return err
	}
	if !serialSQL.Valid || !strings.Contains(serialSQL.String, "(session,job)") {
		if _, err = tx.Exec("DROP INDEX IF EXISTS serial; CREATE UNIQUE INDEX serial ON inbox(session,job) WHERE state='running';"); err != nil {
			return err
		}
	}

	// 3. Normalize route_changes for shared research topics so topic routes
	// apply across participants in chronological seq order.
	var routes []seqScope
	rows, err = tx.Query("SELECT seq, scope FROM route_changes WHERE scope LIKE '%\"research-owner\"%'")
	if err != nil {
		return err
	}
	for rows.Next() {
		var x seqScope
		if err = rows.Scan(&x.seq, &x.key); err != nil {
			rows.Close()
			return err
		}
		if sk := sessionKeyFor(x.key); sk != x.key {
			routes = append(routes, seqScope{x.seq, sk})
		}
	}
	if err = rows.Close(); err != nil {
		return err
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, x := range routes {
		if _, err = tx.Exec("UPDATE route_changes SET scope=? WHERE seq=?", x.key, x.seq); err != nil {
			return err
		}
	}

	// 4. Normalize numbered job bindings (job>0 is globally unique by seq).
	type scopePair struct {
		oldKey, newKey string
		job            int64
	}
	var jobBindings []scopePair
	rows, err = tx.Query("SELECT scope, job FROM bindings WHERE job>0 AND scope LIKE '%\"research-owner\"%'")
	if err != nil {
		return err
	}
	for rows.Next() {
		var p scopePair
		if err = rows.Scan(&p.oldKey, &p.job); err != nil {
			rows.Close()
			return err
		}
		if p.newKey = sessionKeyFor(p.oldKey); p.newKey != p.oldKey {
			jobBindings = append(jobBindings, p)
		}
	}
	if err = rows.Close(); err != nil {
		return err
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, p := range jobBindings {
		if _, err = tx.Exec("UPDATE OR IGNORE bindings SET scope=? WHERE scope=? AND job=?", p.newKey, p.oldKey, p.job); err != nil {
			return err
		}
	}

	// 5. Normalize receipts (job>0 is globally unique by seq).
	var receipts []scopePair
	rows, err = tx.Query("SELECT scope, job FROM receipts WHERE scope LIKE '%\"research-owner\"%'")
	if err != nil {
		return err
	}
	for rows.Next() {
		var p scopePair
		if err = rows.Scan(&p.oldKey, &p.job); err != nil {
			rows.Close()
			return err
		}
		if p.newKey = sessionKeyFor(p.oldKey); p.newKey != p.oldKey {
			receipts = append(receipts, p)
		}
	}
	if err = rows.Close(); err != nil {
		return err
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, p := range receipts {
		if _, err = tx.Exec("UPDATE OR IGNORE receipts SET scope=? WHERE scope=? AND job=?", p.newKey, p.oldKey, p.job); err != nil {
			return err
		}
	}

	// 6. Move open legacy background rows (job=seq) onto their anchor's job
	// so follow-ups serialize with and resume their originating session.
	if _, err = tx.Exec(`UPDATE inbox SET job=coalesce((SELECT a.job FROM background b JOIN inbox a ON a.seq=b.anchor WHERE b.seq=inbox.seq),0)
		WHERE state IN ('background','queued') AND job=seq AND EXISTS(SELECT 1 FROM background b WHERE b.seq=inbox.seq)`); err != nil {
		return err
	}

	// 7. Upgrade clock_start trigger to include background follow-ups on job=0.
	var clockSQL sql.NullString
	if err = tx.QueryRow("SELECT sql FROM sqlite_master WHERE type='trigger' AND name='clock_start'").Scan(&clockSQL); err != nil && err != sql.ErrNoRows {
		return err
	}
	if !clockSQL.Valid || !strings.Contains(clockSQL.String, "cmd='/job'") {
		if _, err = tx.Exec(`DROP TRIGGER IF EXISTS clock_start;
			CREATE TRIGGER clock_start AFTER UPDATE OF state ON inbox WHEN (NEW.job>0 OR NEW.cmd='/job') AND NEW.state='running' AND OLD.state='queued' BEGIN
			INSERT INTO job_clock(seq) VALUES(NEW.seq); END;`); err != nil {
			return err
		}
	}

	// 8. Backfill monotonic turn_order for non-background rows missing an entry.
	if _, err = tx.Exec(`INSERT OR IGNORE INTO turn_order(seq,ord) SELECT seq,seq FROM inbox WHERE state<>'background'`); err != nil {
		return err
	}

	return tx.Commit()
}
