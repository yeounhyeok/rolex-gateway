package store

import (
	"database/sql"
	"encoding/json"
	"rolex/internal/telegram"
	"slices"
)

// Only the selection of evidence and read-only tool hints varies. No model
// call, command, permission or session is created by the selector.
type Plan struct {
	Kind    string
	Focused bool
}

type measurement struct {
	focused, bad bool
	tokens, ms   int64
}

func median(v []int64) int64 {
	slices.Sort(v)
	return (v[(len(v)-1)/2] + v[len(v)/2]) / 2
}

// Newest first. Compare fresh input plus generation, never treat cached tokens
// as newly written tokens. Require a material gain without a large slowdown.
// Periodically revisit the other plan on an actual request, never replay one.
func preferFocused(history []measurement) bool {
	var tokens, times [2][]int64
	var streak int
	for i, v := range history {
		if i == streak && v.focused == history[0].focused {
			streak++
		}
		if v.bad {
			if v.focused && i < 6 {
				return false
			}
			continue
		}
		a := 0
		if v.focused {
			a = 1
		}
		tokens[a] = append(tokens[a], v.tokens)
		times[a] = append(times[a], v.ms)
	}
	if len(tokens[0]) < 4 || len(tokens[1]) < 4 {
		return len(tokens[1]) <= len(tokens[0])
	}
	if streak >= 10 {
		return !history[0].focused
	}
	return median(tokens[1])*100 <= median(tokens[0])*85 && median(times[1])*4 <= median(times[0])*5
}

func (s *Store) ChoosePlan(t Turn, kind string) Plan {
	rows, err := s.db.Query(`SELECT p.focused,p.corrected OR i.state!='done',p.fresh+p.generated,p.elapsed_ms
 FROM plan_samples p JOIN inbox i USING(seq) JOIN outbox o USING(seq) LEFT JOIN turn_order to1 ON to1.seq=i.seq
 WHERE p.backend=? AND p.model=? AND p.resumed=? AND p.kind=? AND i.scope=?
 AND coalesce(to1.ord,i.seq)<? AND i.created>=unixepoch()-30*86400 AND o.state='sent'
 ORDER BY coalesce(to1.ord,p.seq) DESC LIMIT 48`, t.Backend, t.Model, t.Resume, kind, t.Scope.Key(), t.orderSeq())
	if err != nil {
		return Plan{}
	}
	defer rows.Close()
	var history []measurement
	for rows.Next() {
		var v measurement
		if rows.Scan(&v.focused, &v.bad, &v.tokens, &v.ms) != nil {
			return Plan{}
		}
		history = append(history, v)
	}
	if rows.Err() != nil {
		return Plan{}
	}
	return Plan{kind, preferFocused(history)}
}

// Only an explicit correction of the immediately preceding delivered exchange
// counts. A reset, a stop, a different sender or a different topic is a boundary.
func (s *Store) CorrectPrevious(t Turn) error {
	var seq int64
	err := s.db.QueryRow(`SELECT seq FROM outbox WHERE state='sent' AND seq=(
 SELECT i.seq FROM inbox i LEFT JOIN turn_order to1 USING(seq) WHERE i.scope=? AND coalesce(to1.ord,i.seq)<? AND i.job=0 AND i.state!='merged'
 AND (i.cmd IN ('','/new','/stop','/skill') OR (i.cmd='/job' AND i.state<>'background')) AND i.created>=unixepoch()-900 ORDER BY coalesce(to1.ord,i.seq) DESC LIMIT 1)`, t.Scope.Key(), t.orderSeq()).Scan(&seq)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err = s.db.Exec("UPDATE turn_metrics SET corrected=1 WHERE seq=?", seq); err != nil {
		return err
	}
	_, err = s.db.Exec("UPDATE plan_samples SET corrected=1 WHERE seq=?", seq)
	return err
}

func codexTotals(stats []byte) (NativeUsage, bool) {
	return codexCounter(stats, "total")
}
func codexCounter(stats []byte, field string) (NativeUsage, bool) {
	var raw map[string]json.RawMessage
	var t struct{ InputTokens, CachedInputTokens, OutputTokens *int64 }
	if json.Unmarshal(stats, &raw) != nil || json.Unmarshal(raw[field], &t) != nil {
		return NativeUsage{}, false
	}
	for _, n := range []*int64{t.InputTokens, t.CachedInputTokens, t.OutputTokens} {
		if n == nil || *n < 0 || *n > 1<<50 {
			return NativeUsage{}, false
		}
	}
	if *t.CachedInputTokens > *t.InputTokens {
		return NativeUsage{}, false
	}
	return NativeUsage{Input: *t.InputTokens - *t.CachedInputTokens, Read: *t.CachedInputTokens, Output: *t.OutputTokens}, true
}

// Codex reports cumulative thread totals. Never skip an unmetered predecessor
// or substitute the last individual call for an entire multi-tool turn.
func (s *Store) turnUsage(t Turn, stats []byte) (NativeUsage, bool) {
	if t.Backend == "claude" || t.Backend == "anthropic-api" || t.Backend == "agy" && agyMetered(stats) {
		v, err := parseUsage(string(stats))
		return v, err == nil
	}
	if t.Backend != "codex" {
		return NativeUsage{}, false
	}
	// Prefer verified per-turn usage, including compaction. Never subtract
	// native totals from a previous RPC total or vice versa.
	var native struct{ Turn json.RawMessage }
	if json.Unmarshal(stats, &native) != nil {
		return NativeUsage{}, false
	}
	if len(native.Turn) > 0 {
		v, ok := codexCounter(stats, "turn")
		return v, ok && v.Output > 0 && v.Input+v.Read > 0
	}
	v, ok := codexTotals(stats)
	if !ok {
		return NativeUsage{}, false
	}
	if t.Resume {
		var prev []byte
		if s.db.QueryRow(`SELECT u.stats FROM confirmed_turns c LEFT JOIN usage u USING(seq) LEFT JOIN turn_order to1 ON to1.seq=c.seq
   WHERE c.native=? AND c.backend='codex' AND coalesce(to1.ord,c.seq)<? ORDER BY coalesce(to1.ord,c.seq) DESC LIMIT 1`, t.Native, t.orderSeq()).Scan(&prev) != nil {
			return NativeUsage{}, false
		}
		var old struct{ Turn, RpcTotal json.RawMessage }
		if json.Unmarshal(prev, &old) != nil {
			return NativeUsage{}, false
		}
		field := "total"
		if len(old.Turn) > 0 {
			field = "rpcTotal"
		}
		p, ok := codexCounter(prev, field)
		if !ok {
			return NativeUsage{}, false
		}
		v.Input -= p.Input
		v.Read -= p.Read
		v.Output -= p.Output
	}
	return v, v.Input >= 0 && v.Read >= 0 && v.Output > 0 && v.Input+v.Read > 0
}

// Best effort after Finish. Selection and reporting additionally require a
// confirmed Telegram delivery. Nothing here can interfere with the outbox.
func (s *Store) RecordPlan(t Turn, plan Plan, stats []byte, confirmed bool, ms int64, tools int) error {
	if plan.Kind == "" || t.Compacted {
		return nil
	}
	var v NativeUsage
	if confirmed {
		var ok bool
		v, ok = s.turnUsage(t, stats)
		if !ok {
			return nil
		}
	}
	_, err := s.db.Exec(`INSERT INTO plan_samples(seq,backend,model,resumed,kind,focused,fresh,cached,generated,elapsed_ms,tools)
 SELECT seq,?,?,?,?,?,?,?,?,?,? FROM inbox WHERE seq=? AND scope=? AND state IN ('done','unknown')`,
		t.Backend, t.Model, t.Resume, plan.Kind, plan.Focused, v.Input+v.Write, v.Read, v.Output, ms, tools, t.Seq, t.Scope.Key())
	return err
}

func (s *Store) PlanCounts(scope telegram.Scope, backend, model string) (total, focused int) {
	_ = s.db.QueryRow(`SELECT count(*),coalesce(sum(p.focused),0) FROM plan_samples p JOIN inbox i USING(seq) JOIN outbox o USING(seq)
 WHERE i.scope=? AND p.backend=? AND p.model=? AND i.created>=unixepoch()-30*86400
 AND i.state='done' AND o.state='sent' AND p.corrected=0`, scope.Key(), backend, model).Scan(&total, &focused)
	return
}
