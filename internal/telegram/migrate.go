package telegram

import (
	"database/sql"
	"encoding/json"
	"errors"
	_ "modernc.org/sqlite"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
)

type Route struct {
	Profile, Kind string
	Chat          string `json:"chat_id"`
	Thread        string `json:"thread_id"`
	Sender        string `json:"sender_scope"`
	Legacy        string `json:"legacy_session_id"`
	State         string
}
type Manifest struct {
	Version      int
	Purpose, Bot string
	ACL          bool `json:"requires_live_acl"`
	Routes       []Route
	Dormant      []Route `json:"history_only"`
}
type Report struct{ Verified, Groups, Topics, General, Sender, DM, Dormant int }
type origin struct {
	Platform string
	Chat     string `json:"chat_id"`
	Kind     string `json:"chat_type"`
	Thread   string `json:"thread_id"`
	Sender   string `json:"user_id"`
}
type entry struct {
	ID     string `json:"session_id"`
	Origin origin
}

var mismatch = errors.New("history mapping mismatch; do not activate")
var profileName = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func database(root, profile string) (*sql.DB, error) {
	if !profileName.MatchString(profile) {
		return nil, mismatch
	}
	path := root
	if profile != "main" {
		path = filepath.Join(path, "profiles", profile)
	}
	u := url.URL{Scheme: "file", Path: filepath.Join(path, "state.db"), RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(1500)"}
	db, e := sql.Open("sqlite", u.String())
	if e == nil {
		db.SetMaxOpenConns(1)
	}
	return db, e
}
func positive(s string) bool {
	i, e := strconv.ParseInt(s, 10, 64)
	return e == nil && i > 0 && strconv.FormatInt(i, 10) == s
}

// Audit never imports permissions or outbound addresses. Replay is not automatic.
func Audit(root, file, bot string) (Report, error) {
	var out Report
	var m Manifest
	b, e := os.ReadFile(file)
	if e != nil {
		return out, e
	}
	if json.Unmarshal(b, &m) != nil || m.Version != 1 || m.Bot != bot || bot == "" || !m.ACL || m.Purpose != "history_lookup_only_not_authorization_or_send_targets" || len(m.Routes) == 0 {
		return out, mismatch
	}
	db, e := database(root, "main")
	if e != nil {
		return out, e
	}
	defer db.Close()
	idx := map[string]json.RawMessage{}
	b, e = os.ReadFile(filepath.Join(root, "sessions", "sessions.json"))
	if e != nil {
		return out, e
	}
	if e = json.Unmarshal(b, &idx); e != nil {
		return out, e
	}
	rows, e := db.Query(`SELECT session_key,entry_json FROM gateway_routing`)
	if e != nil {
		return out, e
	}
	defer rows.Close()
	live := map[string]origin{}
	for rows.Next() {
		var k string
		var raw []byte
		var v entry
		if e = rows.Scan(&k, &raw); e != nil {
			return out, e
		}
		if json.Unmarshal(raw, &v) != nil {
			return out, mismatch
		}
		if v.Origin.Platform != "telegram" {
			continue
		}
		var indexed entry
		if _, dup := live[v.ID]; dup || v.ID == "" || json.Unmarshal(idx[k], &indexed) != nil || indexed.ID != v.ID {
			return out, mismatch
		}
		live[v.ID] = v.Origin
	}
	if e = rows.Err(); e != nil {
		return out, e
	}
	if len(live) != len(m.Routes) {
		return out, mismatch
	}
	seen := map[[4]string]bool{}
	groups := map[string]string{}
	dbs := map[string]*sql.DB{"main": db}
	for _, r := range m.Routes {
		o, ok := live[r.Legacy]
		key := [4]string{r.Chat, r.Kind, r.Thread, r.Sender}
		if !ok || seen[key] || r.Chat != o.Chat || r.Thread != o.Thread || !positive(o.Sender) || r.State != "" {
			return out, mismatch
		}
		seen[key] = true
		delete(live, r.Legacy)
		switch r.Kind {
		case "topic":
			if !positive(r.Thread) || r.Sender != "" || o.Kind != "group" {
				return out, mismatch
			}
			out.Topics++
			if r.Thread == "1" {
				out.General++
			}
		case "sender", "dm":
			if r.Thread != "" || r.Sender != o.Sender {
				return out, mismatch
			}
			if r.Kind == "dm" {
				if o.Kind != "dm" || o.Chat != o.Sender {
					return out, mismatch
				}
				out.DM++
			} else {
				if o.Kind != "group" {
					return out, mismatch
				}
				out.Sender++
			}
		default:
			return out, mismatch
		}
		if o.Kind == "group" {
			if len(r.Chat) < 2 || r.Chat[0] != '-' || !positive(r.Chat[1:]) {
				return out, mismatch
			}
			if old, ok := groups[r.Chat]; ok && old != r.Profile {
				return out, mismatch
			}
			groups[r.Chat] = r.Profile
		}
		d := dbs[r.Profile]
		if d == nil {
			d, e = database(root, r.Profile)
			if e != nil {
				return out, e
			}
			defer d.Close()
			dbs[r.Profile] = d
		}
		var found int
		e = d.QueryRow(`SELECT 1 FROM sessions WHERE source='telegram' AND id=? AND chat_id=? AND chat_type=? AND coalesce(thread_id,'')=? AND user_id=?`, r.Legacy, r.Chat, o.Kind, r.Thread, o.Sender).Scan(&found)
		if e != nil {
			return out, mismatch
		}
		out.Verified++
	}
	out.Groups = len(groups)
	for _, r := range m.Dormant {
		k := [4]string{r.Chat, "topic", r.Thread, ""}
		if r.Profile == "" || groups[r.Chat] != r.Profile || seen[k] || r.State != "history_only" || !positive(r.Thread) || r.Legacy != "" || r.Sender != "" {
			return out, mismatch
		}
		seen[k] = true
		var found int
		if dbs[r.Profile].QueryRow(`SELECT 1 FROM sessions WHERE source='telegram' AND chat_id=? AND thread_id=? LIMIT 1`, r.Chat, r.Thread).Scan(&found) != nil {
			return out, mismatch
		}
		out.Dormant++
	}
	return out, nil
}
