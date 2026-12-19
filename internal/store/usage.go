package store

import (
	"encoding/json"
	"errors"
	"rolex/internal/telegram"
)

// NativeUsage is provider-reported data for one confirmed turn, never an
// estimate of credits. Absent cache counters must not be counted as zero.
type NativeUsage struct {
	Input  int64 `json:"input_tokens"`
	Read   int64 `json:"cache_read_input_tokens"`
	Write  int64 `json:"cache_creation_input_tokens"`
	Output int64 `json:"output_tokens"`
}

var ErrUnmetered = errors.New("no verified usage")

func (s *Store) RecordInterrupted(t Turn, step []byte) error {
	if t.Backend != "codex" || !json.Valid(step) {
		return ErrUnmetered
	}
	stats, err := json.Marshal(map[string]json.RawMessage{"turn": step})
	if err != nil {
		return err
	}
	v, ok := codexCounter(stats, "turn")
	if !ok || v.Output <= 0 || v.Input+v.Read <= 0 {
		return ErrUnmetered
	}
	_, err = s.db.Exec(`INSERT OR IGNORE INTO partial_usage(seq,fresh,cached,generated)
 SELECT i.seq,?,?,? FROM inbox i JOIN turn_account a USING(seq) WHERE i.seq=? AND i.scope=? AND i.job=?
 AND i.state IN ('redirected','cancelled') AND a.slot='codex' AND NOT EXISTS(SELECT 1 FROM usage WHERE seq=i.seq)`,
		v.Input, v.Read, v.Output, t.Seq, t.Scope.Key(), t.Job)
	return err
}

// Older agy rows contain cumulative, double-subtracted counters.
func agyMetered(stats []byte) bool {
	var h struct {
		Version int `json:"agy_version"`
	}
	return json.Unmarshal(stats, &h) == nil && h.Version == 2
}

func parseUsage(stats string) (NativeUsage, error) {
	var v NativeUsage
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(stats), &fields) != nil {
		return NativeUsage{}, ErrUnmetered
	}
	for k, dst := range map[string]*int64{"input_tokens": &v.Input, "output_tokens": &v.Output, "cache_read_input_tokens": &v.Read, "cache_creation_input_tokens": &v.Write} {
		var n *int64
		if json.Unmarshal(fields[k], &n) != nil || n == nil || *n < 0 || *n > 1<<50 {
			return NativeUsage{}, ErrUnmetered
		}
		*dst = *n
	}
	if v.Output == 0 || v.Input+v.Read+v.Write == 0 {
		return NativeUsage{}, ErrUnmetered
	}
	return v, nil
}

// The caller supplies the already authorized scope. This is not a chat endpoint.
func (s *Store) UsageFor(scope telegram.Scope, seq int64, slot string) (NativeUsage, error) {
	var stats string
	if seq <= 0 || slot == "" || s.db.QueryRow(`SELECT u.stats FROM usage u JOIN turn_account a USING(seq) JOIN inbox i USING(seq) WHERE i.seq=? AND i.scope=? AND i.state='done' AND a.slot=?`, seq, scope.Key(), slot).Scan(&stats) != nil {
		return NativeUsage{}, ErrUnmetered
	}
	return verifiedUsage(slot, stats)
}

func verifiedUsage(slot, stats string) (NativeUsage, error) {
	if slot == "codex" {
		if v, ok := codexCounter([]byte(stats), "turn"); ok && v.Output > 0 && v.Input+v.Read > 0 {
			return v, nil
		}
		return NativeUsage{}, ErrUnmetered
	}
	if slot == "agy" && !agyMetered([]byte(stats)) {
		return NativeUsage{}, ErrUnmetered
	}
	return parseUsage(stats)
}

// Day counts include cache writes as fresh input. Week includes Day.
type TokenUsage struct {
	Fresh, Cached, Output, Week int64
	Count, Missing, WeekMissing int
}

func (u TokenUsage) Day() int64 { return u.Fresh + u.Cached + u.Output }

func (u *TokenUsage) Add(v TokenUsage) {
	u.Fresh += v.Fresh
	u.Cached += v.Cached
	u.Output += v.Output
	u.Count += v.Count
	u.Week += v.Week
	u.Missing += v.Missing
	u.WeekMissing += v.WeekMissing
}

type TokenReport struct {
	Slots         map[string]TokenUsage
	Interrupted   int
	PartialTokens int64
}

// Only the private operator status may request all scopes for this bot.
// Use one snapshot and the same receipt-time windows as the offline report.
// Bindings may have been reset or switched since the answer was delivered.
func (s *Store) StatusUsage(scope telegram.Scope, all bool, now int64) (TokenReport, error) {
	const day = 24 * 60 * 60
	report := TokenReport{Slots: make(map[string]TokenUsage)}
	rows, err := s.db.Query(`SELECT i.created,t.slot,coalesce(u.stats,''),CASE WHEN i.state!='done' THEN p.fresh+p.cached+p.generated ELSE 0 END
 FROM inbox i JOIN turn_account t USING(seq)
 LEFT JOIN outbox o USING(seq) LEFT JOIN usage u USING(seq) LEFT JOIN partial_usage p USING(seq)
 WHERE i.created>=? AND i.created<=? AND i.bot=? AND (? OR i.scope=?)
 AND ((i.state='done' AND o.state='sent') OR
      (i.state IN ('redirected','cancelled') AND t.slot='codex' AND p.seq IS NOT NULL AND i.created>=?))`,
		now-7*day, now, scope.Bot, all, scope.Key(), now-day)
	if err != nil {
		return TokenReport{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var at, partial int64
		var slot, stats string
		if err = rows.Scan(&at, &slot, &stats, &partial); err != nil {
			return TokenReport{}, err
		}
		if partial > 0 {
			report.Interrupted++
			report.PartialTokens += partial
			continue
		}
		recent := at >= now-day
		counts := report.Slots[slot]
		v, e := verifiedUsage(slot, stats)
		if e != nil {
			counts.WeekMissing++
			if recent {
				counts.Missing++
			}
		} else {
			counts.Week += v.Input + v.Write + v.Read + v.Output
			if recent {
				counts.Count++
				counts.Fresh += v.Input + v.Write
				counts.Cached += v.Read
				counts.Output += v.Output
			}
		}
		report.Slots[slot] = counts
	}
	return report, rows.Err()
}
