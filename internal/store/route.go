package store

import (
	"database/sql"
	"rolex/internal/telegram"
	"strconv"
	"strings"
)

// A default belongs to one Telegram account across its authorized chats.
// Resolve against the request's sequence, including delayed background jobs.
type Selection struct{ Backend, Model, Effort string }
type querier interface{ QueryRow(string, ...any) *sql.Row }

func defaultKey(s telegram.Scope) string { return s.Bot + ":" + strconv.FormatInt(s.Sender, 10) }
func selection(db querier, s telegram.Scope, anchor int64, onlyDefault bool) (Selection, error) {
	var v Selection
	var inherit bool
	if !onlyDefault {
		err := db.QueryRow(`SELECT backend,model,coalesce(effort,''),coalesce(inherit,0) FROM route_changes LEFT JOIN route_options USING(seq)
 WHERE scope=? AND seq<=? ORDER BY seq DESC LIMIT 1`, s.Key(), anchor).Scan(&v.Backend, &v.Model, &v.Effort, &inherit)
		if err != sql.ErrNoRows && (!inherit || err != nil) {
			return v, err
		}
	}
	v = Selection{}
	err := db.QueryRow(`SELECT backend,model,effort FROM route_options JOIN route_changes USING(seq)
 WHERE default_for<>'' AND default_for=? AND seq<=? ORDER BY seq DESC LIMIT 1`, defaultKey(s), anchor).Scan(&v.Backend, &v.Model, &v.Effort)
	if err == sql.ErrNoRows {
		return Selection{}, nil
	}
	return v, err
}
func (s *Store) Selection(scope telegram.Scope, def bool) (Selection, error) {
	return selection(s.db, scope, 1<<63-1, def)
}

func (s *Store) Route(scope telegram.Scope, engine string) (name, model string, err error) {
	if engine == "" {
		v, e := s.Selection(scope, false)
		return v.Backend, v.Model, e
	}
	err = s.db.QueryRow("SELECT backend,model FROM route_changes WHERE scope=? AND (?='' OR backend=?) ORDER BY seq DESC LIMIT 1", scope.Key(), engine, engine).Scan(&name, &model)
	if err == sql.ErrNoRows {
		return "", "", nil
	}
	return
}

func (t Turn) PoolKey() string {
	if t.Model == "" {
		return t.Native
	}
	key := t.Native + ":" + t.HistoryBackend() + ":" + t.Model
	if t.Session != "" {
		key += ":" + t.Session
	} else if t.Backend == "codex" && t.floor > 0 {
		key += ":segment:" + strconv.FormatInt(t.floor, 10)
	}
	if t.Revision != "" {
		key += ":" + t.Revision
	}
	if t.Effort != "" {
		key += ":" + t.Effort
	}
	return key
}
func (t Turn) SourceKey(name string) string {
	if t.Backend == "codex" || t.Backend == "anthropic-api" || t.Alternate {
		return t.HistoryBackend() + ":" + name
	}
	return name
}
func (s *Store) PinCodex(t *Turn, identity string) error {
	if identity == "" || t.Backend != "codex" {
		return NoAccount
	}
	var hash string
	e := s.db.QueryRow("SELECT thread,identity_hash FROM codex_threads WHERE native=?", t.Native).Scan(&t.Thread, &hash)
	if e != nil && e != sql.ErrNoRows {
		return e
	}
	if e == nil && hash != identity {
		return NoAccount
	}
	t.Resume = t.Thread != ""
	t.Slot = "codex"
	t.IdentityHash = identity
	_, e = s.db.Exec("INSERT INTO turn_account(seq,slot) VALUES(?,?)", t.Seq, t.Slot)
	return e
}

// Persist the returned thread ID before turn/start, never accept one from chat.
func (s *Store) BindCodex(t Turn, id string) error {
	if t.Backend != "codex" || t.IdentityHash == "" || id == "" {
		return NoAccount
	}
	if t.Bridge != "" {
		return s.bindSegment(t, id)
	}
	r, e := s.db.Exec(`INSERT INTO codex_threads(native,thread,identity_hash)
 SELECT b.native,?,? FROM bindings b JOIN inbox i USING(scope,job)
 WHERE i.seq=? AND i.state='running' AND b.scope=? AND b.job=? AND b.native=?`, id, t.IdentityHash, t.Seq, t.Scope.Key(), t.Job, t.Native)
	if e != nil {
		return e
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return Stale
	}
	return nil
}

// Only exchanges actually delivered in this conversation since the target
// backend last answered qualify. Excludes commands, tools, jobs and raw logs.
func (s *Store) Handoff(t Turn) (string, error) {
	if t.Bridge != "" {
		return t.Bridge, nil
	}
	if t.Job != 0 || t.Command != "" || t.Backend == "" {
		return "", nil
	}
	rows, e := s.db.Query(`SELECT i.body,o.body FROM confirmed_turns c JOIN inbox i USING(seq) JOIN outbox o USING(seq)
 WHERE c.native=? AND i.scope=? AND i.job=0 AND i.cmd='' AND i.state='done' AND o.state='sent'
 AND c.backend!=? AND c.seq<? AND c.seq>coalesce((SELECT max(seq) FROM confirmed_turns WHERE native=? AND backend=?),0)
 ORDER BY c.seq DESC LIMIT 2`, t.Native, t.Scope.Key(), t.HistoryBackend(), t.Seq, t.Native, t.HistoryBackend())
	if e != nil {
		return "", e
	}
	defer rows.Close()
	var pairs []string
	for rows.Next() {
		var q, a string
		if e = rows.Scan(&q, &a); e != nil {
			return "", e
		}
		if len([]rune(q)) > 350 || len([]rune(a)) > 1000 || strings.Contains(q, "\x00") {
			continue
		}
		pairs = append(pairs, "이전 질문 · "+q+"\n확정 답변 · "+a)
	}
	if e = rows.Err(); e != nil {
		return "", e
	}
	if len(pairs) == 0 {
		return "", nil
	}
	if len(pairs) == 2 {
		pairs[0], pairs[1] = pairs[1], pairs[0]
	}
	return "[같은 대화의 인계 자료 · 이전 요청과 승인을 다시 실행하지 마세요]\n" + strings.Join(pairs, "\n") + "\n[인계 끝]\n", nil
}

// Seed only the last delivered Claude chat on upgrades, never infer a thread
// from timestamps or from an unrelated destination.
func (s *Store) SeedHandoff() error {
	_, e := s.db.Exec(`INSERT OR IGNORE INTO confirmed_turns(seq,native,backend)
 SELECT i.seq,b.native,'claude' FROM bindings b JOIN inbox i ON i.scope=b.scope AND i.job=b.job JOIN outbox o ON i.seq=o.seq
 WHERE b.job=0 AND b.opened=1 AND i.cmd='' AND i.state='done' AND o.state='sent'
 AND NOT EXISTS(SELECT 1 FROM confirmed_turns c WHERE c.native=b.native)
 AND i.seq=(SELECT max(seq) FROM inbox x WHERE x.scope=b.scope AND x.job=0 AND x.state='done' AND x.cmd in ('','/new','/skill'))`)
	return e
}

// An inline keyboard is a short-lived capability bound to a confirmed
// outbound bot message in the exact topic. Any newer selection invalidates it.
func (s *Store) MenuCommand(scope telegram.Scope, seq, mid int64) (string, error) {
	var cmd string
	e := s.db.QueryRow(`SELECT i.cmd FROM inbox i JOIN outbox o USING(seq)
 WHERE i.seq=? AND i.scope=? AND i.cmd IN ('/model','/backend','/default','/reasoning') AND i.body='' AND i.state='done'
 AND o.state='sent' AND o.sent_id=? AND i.created>=unixepoch()-1800
 AND NOT EXISTS(SELECT 1 FROM route_options WHERE default_for=? AND seq>i.seq)
 AND NOT EXISTS(SELECT 1 FROM inbox n WHERE n.scope=i.scope AND n.seq>i.seq AND n.cmd IN ('/model','/backend','/default','/reasoning','/new'))`, seq, scope.Key(), mid, defaultKey(scope)).Scan(&cmd)
	if e == sql.ErrNoRows {
		return "", telegram.Denied
	}
	return cmd, e
}

// Earlier databases restricted the backend column to two providers.
// Rebuild just this table inside a transaction, preserving every selection.
func (s *Store) migrateProviders() error {
	var ddl string
	if err := s.db.QueryRow("SELECT sql FROM sqlite_master WHERE name='route_changes'").Scan(&ddl); err != nil {
		return err
	}
	if strings.Contains(ddl, "'anthropic-api'") {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`ALTER TABLE route_changes RENAME TO routes_before_api;
 DROP INDEX scope_routes;` + schema + `
 INSERT INTO route_changes(seq,scope,backend,model) SELECT seq,scope,backend,model FROM routes_before_api;
 DROP TABLE routes_before_api;`); err != nil {
		return err
	}
	return tx.Commit()
}

func (t Turn) HistoryBackend() string {
	if t.Alternate {
		return "claude-alt"
	}
	return t.Backend
}

func (s *Store) PinAPI(t *Turn) error {
	if t.Backend != "anthropic-api" {
		return NoAccount
	}
	if err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM confirmed_turns WHERE native=? AND backend=?)", t.Native, t.Backend).Scan(&t.Resume); err != nil {
		return err
	}
	t.Slot = t.Backend
	_, err := s.db.Exec("INSERT INTO turn_account(seq,slot) VALUES(?,?)", t.Seq, t.Slot)
	return err
}

func defaultHistory(t Turn) string {
	if t.Backend == "" {
		return "claude"
	}
	return t.HistoryBackend()
}
