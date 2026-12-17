package telegram

import (
	"net/url"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Entities are indexed in UTF-16, including in captions. Identity mentions
// carry the target user separately from the displayed text.
func mention(m *Message, bot string, id int64) bool {
	text := utf16.Encode([]rune(m.Text))
	protected := make([]bool, len(text))
	for _, e := range m.Entities {
		if e.Offset < 0 || e.Offset >= len(text) || e.Length <= 0 || e.Length > len(text)-e.Offset {
			continue
		}
		end := e.Offset + e.Length
		switch e.Type {
		case "mention":
			if strings.EqualFold(string(utf16.Decode(text[e.Offset:end])), "@"+bot) {
				return true
			}
		case "text_mention":
			if id > 0 && e.User != nil && e.User.ID == id {
				return true
			}
		case "text_link":
			if u, err := url.Parse(e.URL); err == nil && u.User == nil {
				if u.Scheme == "tg" && u.Host == "user" && id > 0 && u.Query().Get("id") == strconv.FormatInt(id, 10) {
					return true
				}
				if u.Scheme == "https" && u.Host == "t.me" && strings.EqualFold(u.Path, "/"+bot) {
					return true
				}
			}
		case "bold", "italic", "underline", "strikethrough", "spoiler":
			continue
		}
		for i := e.Offset; i < end; i++ {
			protected[i] = true
		}
	}
	// Some clients or bot senders provide a literal tag without an entity.
	// Exclude email, longer handles and quoted/code entities.
	word := func(c uint16) bool {
		return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '@'
	}
	for i, c := range text {
		end := i + 1 + len(bot)
		if c != '@' || end > len(text) || i > 0 && word(text[i-1]) || end < len(text) && word(text[end]) {
			continue
		}
		if !strings.EqualFold(string(utf16.Decode(text[i+1:end])), bot) {
			continue
		}
		ok := true
		for _, skip := range protected[i:end] {
			if skip {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}
