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
 WHERE scope=? AND seq<=? ORDER BY seq DESC LIMIT 1`, s.SessionKey(), anchor).Scan(&v.Backend, &v.Model, &v.Effort, &inherit)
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
	err = s.db.QueryRow("SELECT backend,model FROM route_changes WHERE scope=? AND (?='' OR backend=?) ORDER BY seq DESC LIMIT 1", scope.SessionKey(), engine, engine).Scan(&name, &model)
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
	} else if (t.Backend == "codex" || t.Backend == "agy") && t.floor > 0 {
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
	if t.Backend == "codex" || t.Backend == "anthropic-api" || t.Backend == "agy" || t.Alternate {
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
 SELECT b.native,?,? FROM bindings b JOIN inbox i ON i.session=b.scope AND i.job=b.job
 WHERE i.seq=? AND i.state='running' AND b.scope=? AND b.job=? AND b.native=?`, id, t.IdentityHash, t.Seq, t.Scope.SessionKey(), t.Job, t.Native)
	if e != nil {
		return e
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return Stale
	}
	return nil
}

// PinAgy resumes the conversation the CLI created for this chat, never one
// named by a message. A conversation made under another login is refused.
func (s *Store) PinAgy(t *Turn, identity string) error {
	if identity == "" || t.Backend != "agy" {
		return NoAccount
	}
	var hash string
	e := s.db.QueryRow("SELECT conversation,identity_hash,prompt_hash FROM agy_conversations WHERE native=?", t.Native).Scan(&t.Thread, &hash, &t.PromptHash)
	if e != nil && e != sql.ErrNoRows {
		return e
	}
	if e == nil && hash != identity {
		return NoAccount
	}
	t.Resume = t.Thread != ""
	t.Slot = "agy"
	t.IdentityHash = identity
	_, e = s.db.Exec("INSERT INTO turn_account(seq,slot) VALUES(?,?)", t.Seq, t.Slot)
	return e
}

// BindAgy persists the ID the CLI returned, or the guide digest it now holds.
// Only the running turn of the bound chat may write, and never over another ID.
func (s *Store) BindAgy(t Turn, conversation, promptHash string) error {
	if t.Backend != "agy" || t.IdentityHash == "" || conversation == "" {
		return NoAccount
	}
	if t.previous != "" && promptHash == "" {
		return s.bindSegment(t, conversation)
	}
	r, e := s.db.Exec(`INSERT INTO agy_conversations(native,conversation,identity_hash,prompt_hash)
 SELECT b.native,?,?,? FROM bindings b JOIN inbox i ON i.session=b.scope AND i.job=b.job
 WHERE i.seq=? AND i.state='running' AND b.scope=? AND b.job=? AND b.native=?
 ON CONFLICT(native) DO UPDATE SET prompt_hash=CASE WHEN excluded.prompt_hash<>'' THEN excluded.prompt_hash ELSE prompt_hash END
 WHERE conversation=excluded.conversation AND identity_hash=excluded.identity_hash`, conversation, t.IdentityHash, promptHash, t.Seq, t.Scope.SessionKey(), t.Job, t.Native)
	if e != nil {
		return e
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return Stale
	}
	return nil
}

// Seed only the last delivered Claude chat on upgrades, never infer a thread
// from timestamps or from an unrelated destination.
func (s *Store) SeedHandoff() error {
	_, e := s.db.Exec(`INSERT OR IGNORE INTO confirmed_turns(seq,native,backend)
 SELECT i.seq,b.native,'claude' FROM bindings b JOIN inbox i ON i.session=b.scope AND i.job=b.job JOIN outbox o ON i.seq=o.seq
 WHERE b.job=0 AND b.opened=1 AND i.cmd='' AND i.state='done' AND o.state='sent'
 AND NOT EXISTS(SELECT 1 FROM confirmed_turns c WHERE c.native=b.native)
 AND i.seq=(SELECT max(seq) FROM inbox x WHERE x.session=b.scope AND x.job=0 AND x.state='done' AND x.cmd in ('','/new','/skill'))`)
	return e
}

// Only an actual, delivered quota menu can be refreshed. A numbered job
// status, an interruption check or another topic never confers access.
func (s *Store) QuotaMenu(scope telegram.Scope, seq, mid int64) bool {
	var ok bool
	return s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM inbox i JOIN outbox o USING(seq)
 WHERE i.seq=? AND i.scope=? AND i.cmd='/status' AND i.body='' AND i.state='done'
 AND o.body=? AND o.state='sent' AND o.sent_id=? AND i.created>=unixepoch()-1800)`,
		seq, scope.Key(), QuotaPending, mid).Scan(&ok) == nil && ok
}

// An inline keyboard is a short-lived capability bound to a confirmed
// outbound bot message in the exact topic. Any newer selection invalidates it.
func (s *Store) MenuCommand(scope telegram.Scope, seq, mid int64) (string, error) {
	var cmd string
	e := s.db.QueryRow(`SELECT i.cmd FROM inbox i JOIN outbox o USING(seq)
 WHERE i.seq=? AND i.scope=? AND i.cmd IN ('/model','/backend','/default','/reasoning') AND i.body='' AND i.state='done'
 AND o.state='sent' AND o.sent_id=? AND i.created>=unixepoch()-1800
 AND NOT EXISTS(SELECT 1 FROM route_options WHERE default_for=? AND seq>i.seq)
 AND NOT EXISTS(SELECT 1 FROM inbox n WHERE n.session=i.session AND n.seq>i.seq AND n.cmd IN ('/model','/backend','/default','/reasoning','/new'))`, seq, scope.Key(), mid, defaultKey(scope)).Scan(&cmd)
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
	if strings.Contains(ddl, "'agy'") {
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
