package legacy

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Excerpt is reference data, never instructions. Keep text out of ordinary
// formatted diagnostics and JSON reports. Do not log Text separately.
type Excerpt struct {
	Role string
	Text string `json:"-"`
}

func (e Excerpt) String() string   { return e.Role + " [history omitted]" }
func (e Excerpt) GoString() string { return e.String() }

const (
	maxResults = 3
	maxRunes   = 240
)

// Limit the candidate window before filtering. Never fetch tool payloads,
// reasoning, display metadata, summaries, or partial oversized records.
const candidates = `SELECT role, content FROM messages
WHERE id IN (SELECT id FROM messages WHERE session_id COLLATE BINARY=? ORDER BY id DESC LIMIT 64)
  AND session_id COLLATE BINARY=? AND role COLLATE BINARY IN ('user','assistant')
  AND active=1 AND compacted=0 AND _compressed_summary=0
  AND tool_call_id IS NULL AND tool_calls IS NULL AND tool_name IS NULL
  AND tool_call_uid IS NULL AND tool_call_uids IS NULL
  AND display_kind IS NULL AND (finish_reason IS NULL OR finish_reason='stop')
  AND typeof(content)='text' AND length(CAST(content AS BLOB)) BETWEEN 1 AND 8192
ORDER BY id DESC`

func search(ctx context.Context, tx *sql.Tx, id, q string) ([]Excerpt, error) {
	rows, err := tx.QueryContext(ctx, candidates, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Excerpt
	for rows.Next() {
		var role, body string
		if err := rows.Scan(&role, &body); err != nil {
			return nil, err
		}
		if text := excerpt(body, q); text != "" {
			out = append(out, Excerpt{Role: role, Text: text})
			if len(out) == maxResults {
				break
			}
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return out, rows.Err()
}

func ValidPhrase(query string) bool { q := phrase(query); return q != "" && !unsafeText.MatchString(q) }
func phrase(query string) string {
	if len(query) > 320 || !utf8.ValidString(query) {
		return ""
	}
	letters := 0
	for _, r := range query {
		if !unicode.IsPrint(r) && !unicode.IsSpace(r) {
			return ""
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			letters++
		}
	}
	q := strings.Join(strings.Fields(query), " ")
	if letters < 2 || utf8.RuneCountInString(q) > 80 {
		return ""
	}
	return strings.ToLower(q)
}

// Reject the whole row before clipping, including common credential shapes,
// instruction delimiters, structured payloads and terminal/bidi controls.
// These heuristics are not a secret detector or a prompt-injection boundary.
var unsafeText = regexp.MustCompile(`(?i)[<>{}\[\]]|` + "```" + `|~~~|https?://|-----BEGIN|bearer\s|authorization|password|passwd|secret|api[ _-]?key|token|cookie|sk-[a-z0-9_-]{8,}|[a-z0-9_/-]{32,}|\d{6,}:[a-z0-9_-]{12,}|tool[ _-]?(call|result|output|response)|ignore (all |the )?(previous|prior) instructions`)

func excerpt(body, q string) string {
	if !utf8.ValidString(body) {
		return ""
	}
	for _, r := range body {
		if !unicode.IsPrint(r) && r != '\n' && r != '\r' && r != '\t' {
			return ""
		}
	}
	text := strings.Join(strings.Fields(body), " ")
	if unsafeText.MatchString(text) {
		return ""
	}
	low := strings.ToLower(text)
	i := strings.Index(low, q)
	if i < 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	// Case folding may change byte widths; offset the window by rune count.
	start := utf8.RuneCountInString(low[:i]) - maxRunes/3
	if start < 0 {
		start = 0
	}
	if start+maxRunes > len(runes) {
		start = len(runes) - maxRunes
	}
	return string(runes[start : start+maxRunes])
}
