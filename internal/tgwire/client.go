// Package tgwire connects one Telegram bot to a ROLEX gateway. Use a single
// poller per bot and pass Client.Send to Engine.Deliver, not a retry loop.
package tgwire

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"rolex/internal/store"
	"rolex/internal/telegram"
)

// Client can send while polling. Do not copy it or switch engines mid-stream.
type Client struct {
	botID        int64
	endpoint     string
	http         *http.Client
	poll         sync.Mutex
	offset       int64
	polledDirect bool
}

// New does no I/O. The token must belong to the same bot as the engine policy.
func New(token string) (*Client, error) {
	if token == "" || strings.IndexFunc(token, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == ':' || r == '-' || r == '_')
	}) >= 0 {
		return nil, errors.New("invalid Telegram token")
	}
	prefix, _, _ := strings.Cut(token, ":")
	id, _ := strconv.ParseInt(prefix, 10, 64)
	return &Client{botID: id,
		endpoint: "https://api.telegram.org/bot" + token + "/",
		http: &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

var errResponse = errors.New("invalid Telegram response")

// errParse: Telegram rejected the HTML entities before doing anything.
var errSame = errors.New("Telegram message unchanged")
var errParse = errors.New("Telegram rejected formatting")

// Never expose a URL (contains the token), response description or message body
// through returned errors. Reject truncated, trailing and oversized responses.
func (c *Client) post(ctx context.Context, method string, body, result any) error {
	return c.postAttempt(ctx, method, body, result, true)
}
func (c *Client) postAttempt(ctx context.Context, method string, body, result any, canRetry bool) error {
	data, err := json.Marshal(body)
	if err != nil {
		return errors.New("invalid Telegram request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+method, bytes.NewReader(data))
	if err != nil {
		return errors.New("invalid Telegram endpoint")
	}
	req.GetBody = nil // never replay a POST
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("Telegram transport failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == 429 && canRetry {
			var rate struct {
				Parameters struct {
					Delay int `json:"retry_after"`
				}
			}
			if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&rate) == nil && rate.Parameters.Delay > 0 && rate.Parameters.Delay <= 30 {
				resp.Body.Close()
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Duration(rate.Parameters.Delay) * time.Second):
				}
				return c.postAttempt(ctx, method, body, result, false)
			}
		}
		if resp.StatusCode == http.StatusBadRequest {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			if method == "editMessageText" && bytes.Contains(b, []byte("message is not modified")) {
				return errSame
			}
			if bytes.Contains(b, []byte("parse entities")) {
				return errParse
			}
		}
		return fmt.Errorf("Telegram %s: HTTP %d", method, resp.StatusCode)
	}
	const maxResponse = 4 << 20
	data, err = io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(data) > maxResponse {
		return errResponse
	}
	var envelope struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(data, &envelope) != nil || !envelope.OK || json.Unmarshal(envelope.Result, result) != nil {
		return errResponse
	}
	return nil
}

// DeleteProgress is only used for confirmed bot previews after a new reply
// was delivered. A delete can never trigger another send.
func (c *Client) DeleteProgress(ctx context.Context, s telegram.Scope, id int64) error {
	valid := s.Kind == "topic" && s.Chat < 0 && s.Thread > 0 || s.Kind == "dm" && s.Chat > 0 && s.Thread == 0
	if !valid || id <= 0 || c.botID <= 0 {
		return telegram.Denied
	}
	var ok bool
	if err := c.post(ctx, "deleteMessage", map[string]int64{"chat_id": s.Chat, "message_id": id}, &ok); err != nil {
		return err
	}
	if !ok {
		return errResponse
	}
	return nil
}

// Edit replaces the text of a message this bot sent in the same exact destination.
// Plain text only; a failure never falls back to anything but the caller's own decision.
func (c *Client) Edit(ctx context.Context, s telegram.Scope, id int64, text string) error {
	return c.edit(ctx, s, id, text, nil)
}
func (c *Client) EditMenu(ctx context.Context, s telegram.Scope, id int64, m telegram.Menu) error {
	if m.Keys == nil {
		m.Keys = telegram.Keyboard{}
	}
	return c.edit(ctx, s, id, m.Text, m.Keys)
}
func (c *Client) AnswerButton(ctx context.Context, id, text string) error {
	var ok bool
	if id == "" || c.postAttempt(ctx, "answerCallbackQuery", map[string]string{"callback_query_id": id, "text": text}, &ok, false) != nil || !ok {
		return errResponse
	}
	return nil
}
func (c *Client) edit(ctx context.Context, s telegram.Scope, id int64, text string, keys telegram.Keyboard) error {
	valid := s.Kind == "topic" && s.Chat < 0 && s.Thread > 0 || s.Kind == "dm" && s.Chat > 0 && s.Thread == 0
	if !valid || id <= 0 || text == "" || c.botID <= 0 {
		return errors.New("invalid Telegram edit")
	}
	var sent telegram.Message
	body := map[string]any{"chat_id": s.Chat, "message_id": id, "text": Rich(text), "parse_mode": "HTML", "link_preview_options": map[string]bool{"is_disabled": true}}
	if keys != nil {
		body["reply_markup"] = map[string]any{"inline_keyboard": keys}
	}
	if err := c.post(ctx, "editMessageText", body, &sent); err != nil {
		if err == errSame {
			return nil
		}
		if err != errParse { // HTML rejected: show the text as written
			return err
		}
		body["text"] = text
		delete(body, "parse_mode")
		if err = c.post(ctx, "editMessageText", body, &sent); err != nil {
			return err
		}
	}
	if sent.ID != id || sent.Chat.ID != s.Chat || !sent.From.Bot || sent.From.ID != c.botID {
		return errResponse
	}
	return nil
}

// Send implements gateway.Sender. Only a confirmed message ID may establish a
// reply binding. Any failure leaves Engine.Deliver to quarantine the attempt.
func (c *Client) Send(ctx context.Context, d store.Delivery) (int64, error) {
	return c.SendWithKeys(ctx, d, nil)
}
func (c *Client) SendWithKeys(ctx context.Context, d store.Delivery, keys telegram.Keyboard) (int64, error) {
	s := d.Scope
	valid := s.Kind == "topic" && s.Chat < 0 && s.Thread > 0 ||
		s.Kind == "sender" && s.Chat < 0 && s.Thread == 0 ||
		s.Kind == "dm" && s.Chat > 0 && s.Thread == 0
	if !valid || d.Source <= 0 || d.Body == "" {
		return 0, errors.New("invalid Telegram delivery")
	}
	body := s.Destination() // General (thread 1) intentionally has no numeric target
	if s.Access == "research-owner" {
		body["link_preview_options"] = map[string]bool{"is_disabled": true}
	}
	if d.Command == "/history" {
		if c.botID <= 0 || s.Kind != "dm" || s.Chat != s.Sender || d.Job != 0 || d.ProgressID != 0 {
			return 0, errResponse
		}
		body["protect_content"] = true
		body["allow_paid_broadcast"] = false
		body["link_preview_options"] = map[string]bool{"is_disabled": true}
	}
	body["text"] = d.Body
	if d.Command != "/history" {
		body["text"], body["parse_mode"] = Rich(d.Body), "HTML"
	}
	if len(keys) > 0 {
		body["reply_markup"] = map[string]any{"inline_keyboard": keys}
	}
	body["disable_notification"] = d.ProgressID > 0
	body["reply_parameters"] = map[string]any{
		"message_id": d.Source, "allow_sending_without_reply": false,
	}
	var sent telegram.Message
	if err := c.post(ctx, "sendMessage", body, &sent); err != nil {
		if body["parse_mode"] == nil || err != errParse {
			return 0, err
		}
		body["text"] = d.Body // 400 = rejected before sending, so one plain retry cannot duplicate
		delete(body, "parse_mode")
		if err = c.post(ctx, "sendMessage", body, &sent); err != nil {
			return 0, err
		}
	}
	// Outside a named topic a thread ID can identify an ordinary reply chain.
	if d.Command == "/history" && (sent.Chat.Type != "private" || sent.Text != d.Body || sent.Reply == nil || sent.Reply.From.ID != s.Sender || sent.Reply.Chat.ID != s.Chat || !sent.From.Bot || sent.From.ID != c.botID) {
		return 0, errResponse
	}
	if sent.ID <= 0 || sent.Chat.ID != s.Chat ||
		s.Thread > 1 && sent.Thread != s.Thread ||
		sent.Topic && (s.Kind != "topic" || s.Thread != sent.Thread) ||
		sent.Reply != nil && sent.Reply.ID != d.Source {
		return 0, errResponse
	}
	return sent.ID, nil
}

// RestartNotice is the single source-less system message. Only the enrolled
// private owner can receive it, and no model or chat text can enter it.
func (c *Client) RestartNotice(ctx context.Context, owner telegram.Scope) error {
	if c.botID <= 0 || owner.Kind != "dm" || owner.Access != "owner-dm" || owner.Chat <= 0 || owner.Chat != owner.Sender || owner.Chat == c.botID || owner.Thread != 0 {
		return telegram.Denied
	}
	var sent telegram.Message
	if err := c.postAttempt(ctx, "sendMessage", map[string]any{"chat_id": owner.Chat, "text": store.RestartMessage}, &sent, false); err != nil {
		return err
	}
	if sent.ID <= 0 || sent.Chat.Type != "private" || sent.Chat.ID != owner.Chat || !sent.From.Bot || sent.From.ID != c.botID || sent.Text != store.RestartMessage {
		return errResponse
	}
	return nil
}

// Typing is ephemeral, never an outbox entry or a retried message.
func (c *Client) Typing(ctx context.Context, s telegram.Scope) error {
	valid := s.Kind == "topic" && s.Chat < 0 && s.Thread > 0 || s.Kind == "dm" && s.Chat > 0 && s.Thread == 0
	if !valid || c.botID <= 0 {
		return telegram.Denied
	}
	body := s.Destination()
	body["action"] = "typing"
	var ok bool
	if err := c.postAttempt(ctx, "sendChatAction", body, &ok, false); err != nil {
		return err
	}
	if !ok {
		return errResponse
	}
	return nil
}
