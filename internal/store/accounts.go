package store

import (
	"database/sql"
	"errors"
	"rolex/internal/backend"
	"rolex/internal/telegram"
)

// Immutable account snapshots. A missing percentage is not zero utilization.
type Candidate struct {
	Slot, Hash string
	backend.Load
}

var NoAccount = errors.New("native account assignment unavailable")

// Pin only a live claimed generation. Never bind a legacy resume by guessing.
func (s *Store) Pin(t *Turn, pair [2]Candidate) error {
	a, b := pair[0], pair[1]
	if a.Slot == "" || b.Slot == "" || a.Slot == b.Slot || a.Hash == "" || b.Hash == "" || a.Hash == b.Hash {
		return NoAccount
	}
	for _, c := range pair {
		if c.Known && !(0 <= c.Other && c.Other <= c.Peak && c.Peak <= 100) {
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
	e = tx.QueryRow(`SELECT b.opened,n.slot,n.identity_hash FROM bindings b JOIN inbox i ON i.session=b.scope AND i.job=b.job LEFT JOIN native_account n ON n.native=b.native WHERE i.seq=? AND i.state='running' AND b.native=? AND b.scope=? AND b.job=?`, t.Seq, t.Native, t.Scope.SessionKey(), t.Job).Scan(&opened, &slot, &hash)
	if errors.Is(e, sql.ErrNoRows) {
		return Stale
	}
	if e != nil {
		return e
	}
	// Other providers do not create a subscription transcript.
	if opened && t.Backend == "claude" {
		var otherOnly bool
		e = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM confirmed_turns WHERE native=? AND backend IN ('codex','anthropic-api','agy')) AND NOT EXISTS(SELECT 1 FROM confirmed_turns WHERE native=? AND backend IN ('claude','claude-alt'))", t.Native, t.Native).Scan(&otherOnly)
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
		if chosen.Slot == "" || (t.Job > 0 && chosen.Exhausted()) {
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
		switch {
		case a.Exhausted() && b.Exhausted():
			return NoAccount
		case a.PreferTo(b.Load):
			chosen = a
		case b.PreferTo(a.Load):
			chosen = b
		default:
			chosen = a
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

// Don't alternate every prompt: a new login loses the hot prompt cache.
// Compare the more constrained window first, as for a new assignment.
func switchLogin(current, spare backend.Load, streak int) bool {
	if spare.Exhausted() {
		return false
	}
	if current.Exhausted() {
		return true
	}
	if current.Known && spare.Known {
		diff := current.Peak - spare.Peak
		if diff == 0 {
			diff = current.Other - spare.Other
		}
		if diff >= 3 {
			return true
		}
		if diff <= -3 {
			return false
		}
		if current.Peak >= 95 || spare.Peak >= 95 {
			return diff > 0 || diff == 0 && streak >= 3
		}
	} else if current.Known && current.Peak >= 95 || spare.Known && spare.Peak >= 95 {
		return spare.PreferTo(current)
	}
	return streak >= 3
}

// Return only counters for the operator's own chat. Keep identities, other
// topics and the contents of either transcript out of status messages.
func (s *Store) SubscriptionCounts(scope telegram.Scope, slots [2]string) (counts [2]int, last string, err error) {
	err = s.db.QueryRow(`WITH recent AS (
 SELECT coalesce(to1.ord,c.seq) AS ord, t.slot FROM bindings b JOIN confirmed_turns c USING(native)
 JOIN turn_account t USING(seq) JOIN outbox o USING(seq) LEFT JOIN turn_order to1 ON to1.seq=c.seq
 WHERE b.scope=? AND b.job=0 AND o.state='sent' AND c.backend IN ('claude','claude-alt')
 ORDER BY ord DESC LIMIT 12)
 SELECT count(*) FILTER(WHERE slot=?),count(*) FILTER(WHERE slot=?),
 coalesce((SELECT slot FROM recent ORDER BY ord DESC LIMIT 1),'') FROM recent`, scope.SessionKey(), slots[0], slots[1]).Scan(&counts[0], &counts[1], &last)
	return
}

// Each enrolled account keeps a separate CLI history under its own private
// config directory. Only count successful replies on this binding.
func selectLogin(tx *sql.Tx, t *Turn, primary Candidate, pair [2]Candidate) error {
	other := pair[0]
	if other.Slot == primary.Slot {
		other = pair[1]
	}
	var last string
	var streak int
	err := tx.QueryRow(`WITH recent AS (
 SELECT coalesce(to1.ord,c.seq) AS ord,c.backend,o.state FROM confirmed_turns c JOIN outbox o USING(seq) LEFT JOIN turn_order to1 ON to1.seq=c.seq
 WHERE native=? AND c.backend IN ('claude','claude-alt') ORDER BY ord DESC LIMIT 3)
 SELECT coalesce((SELECT backend FROM recent ORDER BY ord DESC LIMIT 1),''),
 count(*) FILTER(WHERE state='sent' AND backend=(SELECT backend FROM recent ORDER BY ord DESC LIMIT 1))
 FROM recent`, t.Native).Scan(&last, &streak)
	if err != nil {
		return err
	}
	t.Alternate = last == "claude-alt"
	current, spare := primary, other
	if t.Alternate {
		current, spare = spare, current
	}
	if current.Exhausted() && spare.Exhausted() {
		return NoAccount
	}
	if switchLogin(current.Load, spare.Load, streak) {
		t.Alternate = !t.Alternate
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
