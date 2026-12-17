// Package legacy provides explicit, read-only lookup of untrusted history.
// It neither grants access nor installs an automatic context or replay hook.
package legacy

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"unicode/utf8"

	_ "modernc.org/sqlite"
	"rolex/internal/telegram"
)

// Reader is trusted, immutable configuration. Home and Manifest are absolute
// paths. Owner is the exact private scope. Groups must explicitly opt in each
// owner scope; shared topic keys without a sender are never eligible.
// Policy returns the current ACL, not a grant from the history manifest.
type Reader struct {
	Home, Manifest string
	Owner          telegram.Scope
	Groups         map[telegram.Scope]bool
	Policy         func() telegram.Policy
}

func (r Reader) allows(s telegram.Scope) bool {
	o := r.Owner
	if r.Policy == nil || o.Kind != "dm" || o.Chat != o.Sender || o.Sender <= 0 || o.Thread != 0 ||
		s.Bot != o.Bot || s.Sender != o.Sender || (s != o && (s.Chat >= 0 || !r.Groups[s])) {
		return false
	}
	p := r.Policy()
	return p.Allows(o, false) && p.Allows(s, false)
}

// Lookup requires an explicit literal phrase, not an ambient turn or a session
// ID. It returns at most three matches, newest first. Empty results mean no
// match; any failed check returns telegram.Denied without partial results.
func (r Reader) Lookup(ctx context.Context, s telegram.Scope, query string) ([]Excerpt, error) {
	q := phrase(query)
	if q == "" || ctx.Err() != nil || !r.allows(s) {
		return nil, telegram.Denied
	}
	route, key, ok := r.resolve(ctx, s)
	if !ok || ctx.Err() != nil {
		return nil, telegram.Denied
	}
	db, err := open(r.path(s.Profile))
	if err != nil {
		return nil, telegram.Denied
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, telegram.Denied
	}
	defer tx.Rollback()
	// Pin the session identity and message reads to the same SQLite snapshot.
	if !verified(ctx, tx, route, key, s) {
		return nil, telegram.Denied
	}
	out, err := search(ctx, tx, route.Legacy, q)
	if err != nil || ctx.Err() != nil || !r.allows(s) {
		return nil, telegram.Denied
	}
	return out, nil
}

func (r Reader) path(profile string) string {
	if profile == "main" {
		return filepath.Join(r.Home, "state.db")
	}
	return filepath.Join(r.Home, "profiles", profile, "state.db")
}

func open(path string) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=trusted_schema(0)&_pragma=busy_timeout(1500)"}
	db, err := sql.Open("sqlite", u.String())
	if err == nil {
		db.SetMaxOpenConns(1)
	}
	return db, err
}

var profileName = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func regular(path string, limit int64) bool {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(path) || resolved != path {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && (limit == 0 || info.Size() <= limit)
}

// Audit validates the entire manifest, not just the requested route. Guard
// every path it may open and reject changes to either input during the audit.
func (r Reader) resolve(ctx context.Context, s telegram.Scope) (telegram.Route, string, bool) {
	var none telegram.Route
	index := filepath.Join(r.Home, "sessions", "sessions.json")
	if r.Home != filepath.Clean(r.Home) || !regular(r.Manifest, 1<<20) || !regular(index, 16<<20) || !regular(r.path("main"), 0) {
		return none, "", false
	}
	data, err := os.ReadFile(r.Manifest)
	var m telegram.Manifest
	if err != nil || !utf8.Valid(data) || json.Unmarshal(data, &m) != nil || m.Bot != s.Bot {
		return none, "", false
	}
	chat, sender := strconv.FormatInt(s.Chat, 10), strconv.FormatInt(s.Sender, 10)
	thread := ""
	if s.Kind == "topic" {
		thread, sender = strconv.FormatInt(s.Thread, 10), ""
	}
	var match telegram.Route
	for _, v := range m.Routes {
		if !profileName.MatchString(v.Profile) || !regular(r.path(v.Profile), 0) {
			return none, "", false
		}
		if v.Profile == s.Profile && v.Chat == chat && v.Kind == s.Kind && v.Thread == thread && v.Sender == sender {
			if match.Legacy != "" || v.Legacy == "" || v.State != "" {
				return none, "", false
			}
			match = v
		}
	}
	if match.Legacy == "" { // Never infer a session from history_only or a nearby chat.
		return none, "", false
	}
	before, err := os.ReadFile(index)
	if err != nil {
		return none, "", false
	}
	if _, err = telegram.Audit(r.Home, r.Manifest, s.Bot); err != nil {
		return none, "", false
	}
	after, err := os.ReadFile(r.Manifest)
	if err != nil || !bytes.Equal(data, after) {
		return none, "", false
	}
	idx, err := os.ReadFile(index)
	if err != nil || !bytes.Equal(before, idx) {
		return none, "", false
	}
	db, err := open(r.path("main"))
	if err != nil {
		return none, "", false
	}
	defer db.Close()
	key := sessionKey(match, s.Sender)
	var raw string
	var entries map[string]json.RawMessage
	err = db.QueryRowContext(ctx, `SELECT min(entry_json) FROM gateway_routing
		WHERE session_key COLLATE BINARY=? HAVING count(*)=1`, key).Scan(&raw)
	if err != nil || json.Unmarshal(idx, &entries) != nil ||
		!matches([]byte(raw), match, s) || !matches(entries[key], match, s) {
		return none, "", false
	}
	return match, key, true
}

// Mirror Hermes build_session_key for Telegram. The origin user on a shared
// topic describes one participant, not authorship of the whole transcript.
func sessionKey(v telegram.Route, sender int64) string {
	prefix := "agent:" + v.Profile + ":telegram:"
	if v.Kind == "dm" {
		return prefix + "dm:" + v.Chat
	}
	key := prefix + "group:" + v.Chat
	if v.Kind == "topic" {
		key += ":" + v.Thread
	}
	return key + ":" + strconv.FormatInt(sender, 10)
}

type origin struct {
	Platform string `json:"platform"`
	Chat     string `json:"chat_id"`
	Kind     string `json:"chat_type"`
	Thread   string `json:"thread_id"`
	Sender   string `json:"user_id"`
	Profile  string `json:"profile"`
	Bot      string `json:"bot"`
}

func profileMatches(label, profile string) bool {
	// Hermes calls the root DB's profile "default"; the manifest calls it main.
	return label == profile || profile == "main" && label == "default"
}

func (o origin) matches(v telegram.Route, s telegram.Scope) bool {
	kind := "group"
	if v.Kind == "dm" {
		kind = "dm"
	}
	return o.Platform == "telegram" && o.Kind == kind && o.Chat == v.Chat && o.Thread == v.Thread &&
		o.Sender == strconv.FormatInt(s.Sender, 10) && (o.Bot == "" || o.Bot == s.Bot) &&
		(o.Profile == "" || profileMatches(o.Profile, v.Profile))
}

func matches(raw []byte, v telegram.Route, s telegram.Scope) bool {
	var entry struct {
		ID     string `json:"session_id"`
		Key    string `json:"session_key"`
		Origin origin `json:"origin"`
	}
	return json.Unmarshal(raw, &entry) == nil && entry.ID == v.Legacy &&
		(entry.Key == "" || entry.Key == sessionKey(v, s.Sender)) && entry.Origin.matches(v, s)
}

func verified(ctx context.Context, tx *sql.Tx, v telegram.Route, key string, s telegram.Scope) bool {
	var row origin
	var storedKey string
	var raw sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT source, chat_id, chat_type, coalesce(thread_id,''), user_id,
		profile_name, session_key, origin_json FROM sessions WHERE id COLLATE BINARY=? AND archived=0 AND hidden=0 AND auto_archived=0`, v.Legacy).
		Scan(&row.Platform, &row.Chat, &row.Kind, &row.Thread, &row.Sender, &row.Profile, &storedKey, &raw)
	if err != nil || storedKey != key || row.Profile == "" || !row.matches(v, s) {
		return false
	}
	var o origin
	return raw.Valid && json.Unmarshal([]byte(raw.String), &o) == nil && o.matches(v, s)
}
