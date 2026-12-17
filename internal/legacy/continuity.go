package legacy

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"rolex/internal/telegram"
	"strconv"
	"strings"
)

// PriorAnswers is deliberately separate from direct history lookup: a forum
// key without an author cannot identify the author of a user message. Only
// completed assistant answers in the same owner-bound topic qualify.
// Hermes keeps shared routing in the main DB and messages in the profile DB.
func (r Reader) PriorAnswers(ctx context.Context, s telegram.Scope, terms []string) ([]string, error) {
	research := s.Profile == "research-library-617" && s.Access == "research-owner" && s.Kind == "topic" && s.Workspace == "research"
	if !r.allows(s) || (s.Profile != "main" && !research) || s != r.Owner && (s.Kind != "topic" || s.Thread <= 0 || !r.Groups[s]) {
		return nil, telegram.Denied
	}
	dir := r.Home
	index := filepath.Join(dir, "sessions/sessions.json")
	if !regular(r.Manifest, 1<<20) || !regular(index, 16<<20) || !regular(r.path("main"), 0) {
		return nil, telegram.Denied
	}
	data, e := os.ReadFile(r.Manifest)
	var manifest telegram.Manifest
	if e != nil || json.Unmarshal(data, &manifest) != nil || !manifest.ACL || manifest.Version != 1 || manifest.Purpose != "history_lookup_only_not_authorization_or_send_targets" || manifest.Bot != s.Bot {
		return nil, telegram.Denied
	}
	chat := strconv.FormatInt(s.Chat, 10)
	key := "agent:main:telegram:dm:" + chat
	thread, sender := "", chat
	if s.Kind == "topic" {
		thread = strconv.FormatInt(s.Thread, 10)
		sender = ""
		key = "agent:" + s.Profile + ":telegram:group:" + chat + ":" + thread
	}
	var v telegram.Route
	for _, rec := range manifest.Routes {
		if rec.Profile == s.Profile && rec.Chat == chat && rec.Thread == thread && rec.Kind == s.Kind && rec.Sender == sender {
			if v.Legacy != "" || rec.Legacy == "" || rec.State != "" {
				return nil, telegram.Denied
			}
			v = rec
		}
	}
	if v.Legacy == "" {
		return nil, nil
	}
	match := func(raw []byte) bool {
		var a struct {
			ID     string `json:"session_id"`
			Key    string `json:"session_key"`
			Origin origin
		}
		return json.Unmarshal(raw, &a) == nil && a.ID == v.Legacy && a.Key == key && a.Origin.matches(v, s)
	}
	idx, e := os.ReadFile(index)
	var entries map[string]json.RawMessage
	if e != nil || json.Unmarshal(idx, &entries) != nil || !match(entries[key]) {
		return nil, telegram.Denied
	}
	if !regular(r.path(s.Profile), 0) {
		return nil, telegram.Denied
	}
	db, e := open(r.path(s.Profile))
	if e != nil {
		return nil, e
	}
	defer db.Close()
	tx, e := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	var route []byte
	const query = "SELECT min(entry_json) FROM gateway_routing WHERE session_key=? HAVING count(*)=1"
	if research {
		router, err := open(r.path("main"))
		if err != nil {
			return nil, err
		}
		defer router.Close()
		e = router.QueryRowContext(ctx, query, key).Scan(&route)
	} else {
		e = tx.QueryRowContext(ctx, query, key).Scan(&route)
	}
	if e != nil || !match(route) || !verified(ctx, tx, v, key, s) {
		return nil, telegram.Denied
	}
	rows, e := tx.QueryContext(ctx, `SELECT content FROM messages WHERE session_id=? AND role='assistant' AND active=1 AND compacted=0 AND observed=0 AND _compressed_summary=0 AND display_kind IS NULL AND finish_reason='stop' AND tool_calls IS NULL AND tool_call_id IS NULL AND tool_name IS NULL AND tool_call_uid IS NULL AND tool_call_uids IS NULL AND typeof(content)='text' AND length(content) BETWEEN 1 AND 6000 ORDER BY id DESC LIMIT 32`, v.Legacy)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var body string
		if rows.Scan(&body) != nil {
			return nil, telegram.Denied
		}
		for _, line := range strings.Split(body, "\n") {
			for _, q := range terms {
				if !ValidPhrase(q) {
					continue
				}
				if fragment := excerpt(line, phrase(q)); fragment != "" {
					out = append(out, fragment)
					break
				}
			}
			if len(out) == 3 {
				break
			}
		}
		if len(out) == 3 {
			break
		}
	}
	if rows.Err() != nil || !r.allows(s) {
		return nil, telegram.Denied
	}
	return out, nil
}
