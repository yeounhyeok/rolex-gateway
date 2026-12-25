package telegram

import (
	"encoding/json"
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
		case ".mp3", ".ogg", ".oga", ".opus", ".m4a", ".m4b", ".wav", ".aac", ".flac", ".amr", ".aiff", ".aif", ".wma", ".caf", ".weba":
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

// ForwardLabel names the original author of a forwarded message, or "" when
// the message is not forwarded. Hidden senders still carry a display name.
func (m *Message) ForwardLabel() string {
	if len(m.ForwardOrigin) == 0 || string(m.ForwardOrigin) == "null" {
		return ""
	}
	var o struct {
		Type       string `json:"type"`
		SenderName string `json:"sender_user_name"`
		User       *User  `json:"sender_user"`
		Chat       *struct {
			Title    string `json:"title"`
			Username string `json:"username"`
		} `json:"chat"`
		SenderChat *struct {
			Title    string `json:"title"`
			Username string `json:"username"`
		} `json:"sender_chat"`
	}
	if json.Unmarshal(m.ForwardOrigin, &o) != nil {
		return "출처 불명"
	}
	label := strings.TrimSpace(o.SenderName)
	if o.User != nil {
		label = strings.TrimSpace(o.User.FirstName)
		if o.User.Username != "" {
			label += " @" + o.User.Username
		}
	}
	for _, c := range []*struct {
		Title    string `json:"title"`
		Username string `json:"username"`
	}{o.Chat, o.SenderChat} {
		if label == "" && c != nil {
			label = strings.TrimSpace(c.Title)
			if label == "" && c.Username != "" {
				label = "@" + c.Username
			}
		}
	}
	if label == "" {
		return "출처 불명"
	}
	return label
}

var mediaLabel = map[string]string{"voice": "음성", "audio": "오디오", "video": "영상", "image": "이미지"}

// Describe is a one-line, model-readable marker for text-less or forwarded
// messages, so the room history shows that something was shared.
func (m *Message) Describe() string {
	var parts []string
	if from := m.ForwardLabel(); from != "" {
		parts = append(parts, "[전달됨 · 원출처 "+from+"]")
	}
	if file, kind := m.Media(); file != nil {
		label := mediaLabel[kind]
		if label == "" {
			label = "파일"
		}
		name := strings.TrimSpace(file.Name)
		if m.Sticker != nil {
			label, name = "스티커", ""
		}
		if name != "" {
			label += " " + name
		}
		parts = append(parts, "[첨부: "+label+"]")
	}
	return strings.Join(parts, " ")
}
