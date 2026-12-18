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
