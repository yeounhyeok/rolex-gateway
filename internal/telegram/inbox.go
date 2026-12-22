package telegram

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

var Denied = errors.New("message not admitted")

type User struct {
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
	ID        int64
	Bot       bool `json:"is_bot"`
}
type Chat struct {
	ID    int64
	Type  string
	Forum bool `json:"is_forum"`
}
type Entity struct {
	User           *User
	URL            string
	Type           string
	Offset, Length int
}
type File struct {
	ID       string `json:"file_id"`
	Name     string `json:"file_name"`
	Animated bool   `json:"is_animated"`
	Video    bool   `json:"is_video"`
	Size     int64  `json:"file_size"`
	MIME     string `json:"mime_type"`
}
type Message struct {
	ForwardOrigin                                   json.RawMessage `json:"forward_origin"`
	ViaBot                                          *User           `json:"via_bot"`
	CaptionEntities                                 []Entity        `json:"caption_entities"`
	Caption                                         string          `json:"caption"`
	Photo                                           []File          `json:"photo"`
	Document                                        *File           `json:"document"`
	Voice, Video, Audio, Sticker, Animation         *File
	VideoNote                                       *File `json:"video_note"`
	Contact, Location, Venue, Poll, Dice, Checklist json.RawMessage
	FileID, FileType                                string `json:"-"`
	ID                                              int64  `json:"message_id"`
	Date                                            int64  `json:"date,omitempty"`
	From                                            User
	Chat                                            Chat
	Text                                            string
	Entities                                        []Entity
	Topic                                           bool     `json:"is_topic_message"`
	Thread                                          int64    `json:"message_thread_id"`
	Reply                                           *Message `json:"reply_to_message"`
	SenderChat                                      *Chat    `json:"sender_chat"`
	Business                                        string   `json:"business_connection_id"`
}
type Update struct {
	ID      int64 `json:"update_id"`
	Message *Message
}
type Rule struct {
	AllowSkills                bool
	Profile, Workspace, Access string
	Users, Admins              map[int64]bool
	PeerBots                   map[int64]bool // enrolled group actors, with expected Telegram is_bot value
	Members, Free, Private     bool
	Since                      int64
	OnlyThread                 int64 // zero for existing rules; positive restricts to one forum topic
}
type Policy struct {
	Bot   string
	BotID int64
	Chats map[int64]Rule
}
type Scope struct {
	Enrolled                              bool `json:"enrolled,omitempty"`
	Bot, Profile, Workspace, Access, Kind string
	Chat, Thread, Sender                  int64
}

func (s Scope) Key() string { b, _ := json.Marshal(s); return string(b) }
func (s Scope) SharedTopic() bool {
	return s.Access == "research-owner" && s.Kind == "topic" && s.Chat < 0 && s.Thread > 0
}
func (s Scope) SessionScope() Scope {
	if !s.SharedTopic() {
		return s
	}
	s.Sender = 0
	s.Enrolled = false
	return s
}
func (s Scope) SessionKey() string { return s.SessionScope().Key() }
func (s Scope) Destination() map[string]any {
	d := map[string]any{"chat_id": s.Chat}
	if s.Kind == "topic" && s.Thread > 1 {
		d["message_thread_id"] = s.Thread
	}
	return d
}

type Input struct {
	Force                        bool
	FromPicker                   bool // internal callback, edit the verified menu in place
	Effort                       string
	SaveDefault, Inherit         bool
	Backend, Model               string // validated internally before persistence
	Scope                        Scope
	UpdateID, MessageID, ReplyID int64
	Command, Text                string
	FileID, FileType             string
	Reply                        string // set by the engine for commands it answers itself
	Interrupt                    bool   // interrupt a running chat, never a numbered job
	Wait                         bool   // /queue explicitly waits for the current answer
}

// AddressedTo excludes automatic replies to the forum topic starter.
func (m *Message) AddressedTo(bot string, id int64) bool {
	if m.Reply != nil && m.Reply.From.Bot && m.Reply.From.ID == id && m.Reply.Chat.ID == m.Chat.ID && (!m.Topic || m.Reply.ID != m.Thread) {
		return true
	}
	return mention(m, bot, id)
}
func (p Policy) Admit(u Update) (Input, error) {
	var in Input
	m := u.Message
	if m == nil || u.ID < 0 || m.ID <= 0 || m.From.ID == p.BotID || m.From.ID <= 0 || m.SenderChat != nil || m.Business != "" || p.Bot == "" || p.BotID <= 0 || strings.TrimSpace(m.Text) == "" {
		return in, Denied
	}
	r, ok := p.Chats[m.Chat.ID]
	dm := m.Chat.Type == "private"
	sender := m.From.ID
	if isBot, peer := r.PeerBots[sender]; peer {
		if dm || !m.Chat.Forum || m.From.Bot != isBot || !r.Users[sender] || !r.Admins[sender] {
			return in, Denied
		}
	} else if m.From.Bot {
		return in, Denied
	}
	if !ok || (r.Since > 0 && m.Date < r.Since) || r.Private != dm || r.Profile == "" || r.Workspace == "" || r.Access == "" || (!r.Users[sender] && (dm || !r.Members)) {
		return in, Denied
	}
	_, enrolled := r.PeerBots[sender]
	s := Scope{Enrolled: enrolled, Bot: p.Bot, Profile: r.Profile, Workspace: r.Workspace, Access: r.Access, Chat: m.Chat.ID, Sender: sender}
	switch {
	case dm:
		if sender != m.Chat.ID || m.Topic || m.Thread != 0 {
			return in, Denied
		}
		s.Kind = "dm"
	case m.Chat.Type != "group" && m.Chat.Type != "supergroup":
		return in, Denied
	case m.Topic:
		if !m.Chat.Forum || m.Thread < 1 {
			return in, Denied
		}
		s.Kind = "topic"
		s.Thread = m.Thread
	case m.Chat.Forum:
		s.Kind = "topic"
		s.Thread = 1 // General: reply chains are not topic IDs
	default:
		s.Kind = "sender"
	}
	botReply := m.Reply != nil && m.Reply.From.ID == p.BotID && m.Reply.From.Bot && m.Reply.Chat.ID == s.Chat
	if botReply && m.Topic && m.Reply.ID == m.Thread {
		botReply = false
	}
	if botReply && (m.Reply.ID <= 0 || (m.Reply.Topic && (s.Kind != "topic" || s.Thread != m.Reply.Thread))) {
		return Input{}, Denied
	}
	if botReply {
		in.ReplyID = m.Reply.ID
	}
	text := strings.TrimSpace(m.Text)
	cmd := ""
	stripped := false
	if strings.HasPrefix(text, "/") {
		word := strings.Fields(text)[0]
		key, to, directed := strings.Cut(word, "@")
		if !r.Admins[sender] || (directed && !strings.EqualFold(to, p.Bot)) {
			return Input{}, Denied
		}
		switch key {
		case "/restart":
			if text != word || m.FileID != "" || m.Caption != "" || len(m.ForwardOrigin) != 0 || m.ViaBot != nil {
				return Input{}, Denied
			}
			cmd = key
		case "/tool", "/approve", "/deny":
			if !dm || (key == "/tool") == botReply {
				return Input{}, Denied
			}
			if key != "/tool" && text != word {
				return Input{}, Denied
			}
			cmd = key
		case "/history", "/memory":
			if m.Reply != nil {
				return Input{}, Denied
			}
			cmd = key
		case "/continue":
			if m.Reply != nil {
				return Input{}, Denied
			}
			cmd = key
		case "/skill":
			if (!dm && !r.AllowSkills) || botReply {
				return Input{}, Denied
			}
			cmd = key
		case "/help", "/start", "/job", "/stop", "/new", "/receipt", "/jobs", "/status", "/usage":
			cmd = key
		case "/model", "/backend", "/default", "/reasoning":
			if len(text) > len(word)+60 {
				return Input{}, Denied
			}
			cmd = key
		case "/now", "/queue":
			// Plain chat text. /queue waits its turn; /now cancels the running chat turn first.
			if strings.TrimSpace(text[len(word):]) == "" {
				switch {
				case m.FileID != "":
					text = word + " 첨부 자료를 확인해 주세요."
				case key == "/now":
					cmd = key // release the waiting chat without inventing another prompt
				default:
					return Input{}, Denied
				}
			}
			in.Interrupt = key == "/now"
			in.Force = in.Interrupt
			in.Wait = key == "/queue"
			stripped = true
		default:
			return Input{}, Denied
		}
		text = strings.TrimSpace(text[len(word):])
		if ((cmd == "/job" || cmd == "/skill") && text == "") || (cmd == "/new" && text != "") {
			return Input{}, Denied
		}
		if cmd == "/continue" {
			if _, _, ok := Continuation(text); !ok {
				return Input{}, Denied
			}
		}
		if (cmd == "/jobs" || cmd == "/usage") && text != "" {
			return Input{}, Denied
		}
		if cmd == "/receipt" || ((cmd == "/stop" || cmd == "/status") && text != "") {
			if id, err := strconv.ParseInt(text, 10, 64); err != nil || id <= 0 {
				return Input{}, Denied
			}
		}
	} else if !dm && !r.Free && !botReply && !mention(m, p.Bot, p.BotID) {
		return Input{}, Denied
	}
	if cmd == "" && !stripped && !botReply && r.Admins[sender] {
		// Narrow, read-only shortcuts. Never infer permission to run a command.
		question := strings.Join(strings.Fields(strings.TrimRight(text, "?？!. ")), "")
		switch question {
		case "아까그거어디까지됐어요", "아까그거어디까지됐어", "아까그거어디까지됐나요", "지금작업상태", "진행중인작업보여줘", "작업현황", "작업상태":
			cmd = "/jobs"
			text = ""
		}
	}
	if !p.Allows(s, cmd != "") {
		return Input{}, Denied
	}
	in.FileID, in.FileType = m.FileID, m.FileType
	in.Scope = s
	in.UpdateID = u.ID
	in.MessageID = m.ID
	in.Command = cmd
	in.Text = text
	if cmd == "" && !stripped {
		in.Text = m.Text
	}
	return in, nil
}
