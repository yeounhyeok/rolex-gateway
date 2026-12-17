package store

import (
	"database/sql"
	"errors"
)

// Immutable account snapshots. A missing percentage is not zero utilization.
type Candidate struct {
	Slot, Hash string
	Percent    int
	Known      bool
}

var NoAccount = errors.New("native account assignment unavailable")

// Pin only a live claimed generation. Never bind a legacy resume by guessing.
func (s *Store) Pin(t *Turn, pair [2]Candidate) error {
	a, b := pair[0], pair[1]
	if a.Slot == "" || b.Slot == "" || a.Slot == b.Slot || a.Hash == "" || b.Hash == "" || a.Hash == b.Hash {
		return NoAccount
	}
	for _, c := range pair {
		if c.Known && (c.Percent < 0 || c.Percent > 100) {
			return NoAccount
		}
	}
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var opened bool
	var slot, hash sql.NullString
	e = tx.QueryRow(`SELECT b.opened,n.slot,n.identity_hash FROM bindings b JOIN inbox i USING(scope,job) LEFT JOIN native_account n ON n.native=b.native WHERE i.seq=? AND i.state='running' AND b.native=? AND b.scope=? AND b.job=?`, t.Seq, t.Native, t.Scope.Key(), t.Job).Scan(&opened, &slot, &hash)
	if errors.Is(e, sql.ErrNoRows) {
		return Stale
	}
	if e != nil {
		return e
	}
	// Other providers do not create a subscription transcript.
	if opened && t.Backend == "claude" {
		var otherOnly bool
		e = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM confirmed_turns WHERE native=? AND backend IN ('codex','anthropic-api')) AND NOT EXISTS(SELECT 1 FROM confirmed_turns WHERE native=? AND backend IN ('claude','claude-alt'))", t.Native, t.Native).Scan(&otherOnly)
		if e != nil {
			return e
		}
		if otherOnly {
			opened = false
			t.Resume = false
		}
	}
	var chosen Candidate
	if slot.Valid {
		for _, x := range pair {
			if x.Slot == slot.String && x.Hash == hash.String {
				chosen = x
			}
		}
		if chosen.Slot == "" {
			return NoAccount
		}
		if t.Backend == "claude" && t.Job == 0 {
			if e := selectLogin(tx, t, chosen, pair); e != nil {
				return e
			}
			if t.Alternate {
				if chosen.Slot == a.Slot {
					chosen = b
				} else {
					chosen = a
				}
			}
		}
	} else {
		if opened || t.Resume {
			return NoAccount
		}
		chosen = a
		if a.Known && a.Percent == 100 && b.Known && b.Percent == 100 {
			return NoAccount
		}
		if a.Known && a.Percent == 100 {
			chosen = b
		} else if b.Known && b.Percent == 100 {
			chosen = a
		} else if a.Known && b.Known && a.Percent != b.Percent {
			if b.Percent < a.Percent {
				chosen = b
			}
		} else {
			var last string
			e = tx.QueryRow(`SELECT slot FROM new_assignments ORDER BY seq DESC LIMIT 1`).Scan(&last)
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				return e
			}
			if last == a.Slot {
				chosen = b
			}
		}
		if _, e = tx.Exec(`INSERT INTO native_account(native,slot,identity_hash) VALUES(?,?,?)`, t.Native, chosen.Slot, chosen.Hash); e != nil {
			return e
		}
	}
	if _, e = tx.Exec(`INSERT INTO turn_account(seq,slot) VALUES(?,?)`, t.Seq, chosen.Slot); e != nil {
		return e
	}
	if !slot.Valid {
		if _, e = tx.Exec(`INSERT INTO new_assignments(seq,slot) VALUES(?,?)`, t.Seq, chosen.Slot); e != nil {
			return e
		}
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	t.Slot, t.IdentityHash = chosen.Slot, chosen.Hash
	return nil
}

// Each enrolled account keeps a separate CLI history under its own private
// config directory. Never move credentials or copy a live transcript.
// Stay warm for small differences. Cross the boundary only between requests.
func selectLogin(tx *sql.Tx, t *Turn, primary Candidate, pair [2]Candidate) error {
	other := pair[0]
	if other.Slot == primary.Slot {
		other = pair[1]
	}
	var last string
	err := tx.QueryRow(`SELECT backend FROM confirmed_turns WHERE native=? AND backend IN ('claude','claude-alt') ORDER BY seq DESC LIMIT 1`, t.Native).Scan(&last)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	t.Alternate = last == "claude-alt"
	current, spare := primary, other
	if t.Alternate {
		current, spare = spare, current
	}
	if current.Known {
		if current.Percent >= 100 && spare.Known && spare.Percent >= 100 {
			return NoAccount
		}
		if current.Percent >= 100 || (spare.Known && current.Percent-spare.Percent >= 10) {
			t.Alternate = !t.Alternate
		}
	}
	if t.Alternate {
		if _, e := tx.Exec("INSERT OR IGNORE INTO alternate_account VALUES(?,?,?)", t.Native, other.Slot, other.Hash); e != nil {
			return e
		}
		var valid bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM alternate_account WHERE native=? AND slot=? AND identity_hash=?)", t.Native, other.Slot, other.Hash).Scan(&valid); err != nil || !valid {
			return NoAccount
		}
	}
	return tx.QueryRow("SELECT EXISTS(SELECT 1 FROM confirmed_turns WHERE native=? AND backend=?)", t.Native, t.HistoryBackend()).Scan(&t.Resume)
}
