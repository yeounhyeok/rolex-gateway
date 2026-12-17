package telegram

import (
	"strconv"
	"strings"
)

// Continuation is explicit: no implicit latest job, no nested commands.
func Continuation(text string) (int64, string, bool) {
	word, rest, ok := strings.Cut(text, " ")
	rest = strings.TrimSpace(rest)
	word = strings.TrimPrefix(word, "#")
	n, e := strconv.ParseInt(word, 10, 64)
	if !ok || e != nil || n <= 0 || strconv.FormatInt(n, 10) != word || rest == "" || strings.HasPrefix(rest, "/") {
		return 0, "", false
	}
	return n, rest, true
}
