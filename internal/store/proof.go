package store

import (
	"crypto/sha256"
	"database/sql"
	"strings"
)

func clearSupplied(tx *sql.Tx, t Turn) error {
	_, err := tx.Exec(`DELETE FROM supplied WHERE native=? AND CASE WHEN name LIKE 'codex:%' THEN 'codex' WHEN name LIKE 'anthropic-api:%' THEN 'anthropic-api' WHEN name LIKE 'agy:%' THEN 'agy' WHEN name LIKE 'claude-alt:%' THEN 'claude-alt' ELSE 'claude' END=?`, t.Native, defaultHistory(t))
	return err
}

// Only text actually included in the prompt can be proved. Runtime switches
// (for example the local-only flag) must be recomputed after compaction.
func provable(name string) bool {
	return name == "guide:topic" || strings.HasPrefix(name, "ref:") || strings.HasPrefix(name, "room:") || strings.HasPrefix(name, "skill:") || strings.HasPrefix(name, "lesson:")
}

func saveSupplied(tx *sql.Tx, t Turn) error {
	hash := sha256.Sum256([]byte(t.Text))
	if t.Compacted {
		if t.Backend != "codex" || len(t.Retained) == 0 {
			return clearSupplied(tx, t)
		}
		rows, err := tx.Query(`SELECT s.name,p.proof FROM supplied s LEFT JOIN input_proof p USING(native,name) WHERE s.native=? AND s.name LIKE 'codex:%'`, t.Native)
		if err != nil {
			return err
		}
		var drop []string
		for rows.Next() {
			var name string
			var b []byte
			if err = rows.Scan(&name, &b); err != nil {
				rows.Close()
				return err
			}
			if len(b) != 32 || !t.Retained[[32]byte(b)] {
				drop = append(drop, name)
			}
		}
		if err = rows.Close(); err != nil {
			return err
		}
		if err = rows.Err(); err != nil {
			return err
		}
		for _, name := range drop {
			if _, err = tx.Exec("DELETE FROM supplied WHERE native=? AND name=?", t.Native, name); err != nil {
				return err
			}
		}
		if !t.Retained[hash] {
			return nil
		}
	}
	for name, digest := range t.Supplied {
		if t.Compacted && !provable(name) {
			continue
		}
		key := t.SourceKey(name)
		if _, err := tx.Exec(`INSERT INTO supplied(native,name,digest) VALUES(?,?,?) ON CONFLICT(native,name) DO UPDATE SET digest=excluded.digest`, t.Native, key, digest); err != nil {
			return err
		}
		if t.Backend == "codex" && provable(name) {
			if _, err := tx.Exec(`INSERT INTO input_proof(native,name,proof) VALUES(?,?,?) ON CONFLICT(native,name) DO UPDATE SET proof=excluded.proof`, t.Native, key, hash[:]); err != nil {
				return err
			}
		}
	}
	return nil
}
