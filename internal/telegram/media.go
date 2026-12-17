package telegram

import (
	"path/filepath"
	"regexp"
	"strings"
)

const MaxFileBytes = 20 << 20

var extension = regexp.MustCompile(`^\.[a-zA-Z0-9]{1,12}$`)

// Prefer a native Telegram type. Animations can also arrive as documents.
func (m *Message) Media() (*File, string) {
	switch {
	case m.Voice != nil:
		return m.Voice, "voice"
	case m.Audio != nil:
		return m.Audio, "audio"
	case m.VideoNote != nil:
		return m.VideoNote, "video"
	case m.Video != nil:
		return m.Video, "video"
	case m.Animation != nil:
		return m.Animation, "video"
	case m.Sticker != nil:
		if m.Sticker.Video {
			return m.Sticker, "video"
		}
		if m.Sticker.Animated {
			return m.Sticker, "file.tgs"
		}
		return m.Sticker, "image"
	case len(m.Photo) > 0:
		return &m.Photo[len(m.Photo)-1], "image"
	case m.Document != nil:
		d := m.Document
		mime := strings.ToLower(d.MIME)
		ext := strings.ToLower(filepath.Ext(d.Name))
		switch {
		case strings.HasPrefix(mime, "audio/"):
			return d, "audio"
		case strings.HasPrefix(mime, "video/"):
			return d, "video"
		case strings.HasPrefix(mime, "image/") && mime != "image/gif":
			return d, "image"
		case mime == "application/pdf":
			return d, "pdf"
		case strings.HasPrefix(mime, "text/") || mime == "application/json":
			return d, "text"
		}
		switch ext {
		case ".mp3", ".ogg", ".oga", ".opus", ".m4a", ".wav", ".aac", ".flac", ".amr", ".aiff", ".wma":
			return d, "audio"
		case ".gif", ".mp4", ".mov", ".mkv", ".webm", ".avi", ".m4v", ".3gp":
			return d, "video"
		case ".jpg", ".jpeg", ".png", ".webp":
			return d, "image"
		case ".pdf":
			return d, "pdf"
		case ".txt", ".md", ".csv", ".json", ".yaml", ".yml", ".log", ".srt":
			return d, "text"
		}
		if extension.MatchString(ext) {
			return d, "file" + ext
		}
		return d, "file.bin"
	}
	return nil, ""
}
