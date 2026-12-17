package tgwire

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"regexp"
	"rolex/internal/telegram"
	"strings"
	"sync"
	"time"
)

// Production intake preserves the complete Telegram update for a separately
// authorized shared profile. Only advance the offset after a durable handoff.
type Incoming struct {
	ID       *int64             `json:"update_id"`
	Message  *telegram.Message  `json:"message"`
	Edited   *telegram.Message  `json:"edited_message"`
	Callback *telegram.Callback `json:"callback_query"`
}

func (u Incoming) ChatID() int64 {
	if u.Message != nil {
		return u.Message.Chat.ID
	}
	if u.Edited != nil {
		return u.Edited.Chat.ID
	}
	if u.Callback != nil && u.Callback.Message != nil {
		return u.Callback.Message.Chat.ID
	}
	return 0
}
func (c *Client) CheckDirect(ctx context.Context, bot int64, name string) error {
	if err := c.VerifyRelay(ctx, bot, name); err != nil {
		return err
	}
	var h struct{ URL *string }
	if c.post(ctx, "getWebhookInfo", struct{}{}, &h) != nil || h.URL == nil || *h.URL != "" {
		return errResponse
	}
	return nil
}
func (c *Client) PollDirect(ctx context.Context, accept func(Incoming, json.RawMessage) error) error {
	if !c.poll.TryLock() {
		return errors.New("poll already active")
	}
	defer c.poll.Unlock()
	var rows []json.RawMessage
	// Confirm readiness immediately after a restart, even in a quiet chat.
	timeout := 18
	if !c.polledDirect {
		timeout = 0
	}
	request := map[string]any{"offset": c.offset, "limit": 20, "timeout": timeout, "allowed_updates": []string{"message", "edited_message", "callback_query"}}
	if e := c.post(ctx, "getUpdates", request, &rows); e != nil {
		return e
	}
	if rows == nil || len(rows) > 20 {
		return errResponse
	}
	c.polledDirect = true
	batch := make([]Incoming, len(rows))
	prev := int64(-1)
	for i, row := range rows {
		u := &batch[i]
		if json.Unmarshal(row, u) != nil || u.ID == nil || *u.ID <= prev || *u.ID == math.MaxInt64 {
			return errResponse
		}
		prev = *u.ID
	}
	for i, u := range batch {
		if *u.ID < c.offset {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := accept(u, rows[i]); err != nil {
			return err
		}
		c.offset = *u.ID + 1
	}
	return nil
}

var filePath = regexp.MustCompile("^([[:alnum:]_-]+/)*[[:alnum:]_-]+([.][[:alnum:]_-]+)*$")

func (c *Client) Download(ctx context.Context, id string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var f struct {
		Path string `json:"file_path"`
		Size int64  `json:"file_size"`
	}
	const limit = telegram.MaxFileBytes
	if id == "" || c.post(ctx, "getFile", map[string]string{"file_id": id}, &f) != nil || !filePath.MatchString(f.Path) || f.Size > limit {
		return nil, errResponse
	}
	url := strings.Replace(c.endpoint, "/bot", "/file/bot", 1) + f.Path
	req, e := http.NewRequestWithContext(ctx, "GET", url, nil)
	if e != nil {
		return nil, errResponse
	}
	resp, e := c.http.Do(req)
	if e != nil {
		return nil, errResponse
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, errResponse
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if e != nil || len(b) > limit || len(b) == 0 {
		return nil, errResponse
	}
	return b, nil
}

// Verify that the private forum still consists of the bot and its owner.

func (c *Client) PrivateForum(group, owner int64) func(context.Context) bool {
	return c.forumGuard(group, owner, true)
}
func (c *Client) SharedForum(group, owner int64) func(context.Context) bool {
	return c.forumGuard(group, owner, false)
}
func (c *Client) forumGuard(group, owner int64, private bool) func(context.Context) bool {
	var mu sync.Mutex
	var until time.Time
	return func(ctx context.Context) bool {
		mu.Lock()
		defer mu.Unlock()
		if time.Now().Before(until) {
			return true
		}
		sub, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		var count int
		var user struct {
			Status string
			User   struct{ ID int64 }
		}
		if private && (c.post(sub, "getChatMemberCount", map[string]int64{"chat_id": group}, &count) != nil || count != 2) {
			return false
		}
		if c.post(sub, "getChatMember", map[string]int64{"chat_id": group, "user_id": owner}, &user) != nil || user.User.ID != owner || user.Status != "creator" && user.Status != "administrator" && (!private || user.Status != "member") {
			return false
		}
		until = time.Now().Add(12 * time.Second)
		return true
	}
}

// MemberGuard checks a pinned ID and its account type before using a peer grant.
func (c *Client) MemberGuard(group int64, peers map[int64]bool) func(context.Context, telegram.Scope) bool {
	var mu sync.Mutex
	until := make(map[int64]time.Time)
	return func(ctx context.Context, s telegram.Scope) bool {
		bot, ok := peers[s.Sender]
		if !ok || s.Chat != group || s.Kind != "topic" {
			return false
		}
		mu.Lock()
		defer mu.Unlock()
		if time.Now().Before(until[s.Sender]) {
			return true
		}
		sub, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		var r struct {
			Status string
			User   telegram.User
		}
		if c.post(sub, "getChatMember", map[string]int64{"chat_id": group, "user_id": s.Sender}, &r) != nil || r.User.ID != s.Sender || r.User.Bot != bot || (r.Status != "member" && r.Status != "administrator" && r.Status != "creator") {
			return false
		}
		until[s.Sender] = time.Now().Add(12 * time.Second)
		return true
	}
}
