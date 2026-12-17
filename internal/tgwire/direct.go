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
	"time"
)

// Production intake preserves the complete Telegram update for a separately
// authorized shared profile. Only advance the offset after a durable handoff.
type Incoming struct {
	ID       *int64                               `json:"update_id"`
	Message  *telegram.Message                    `json:"message"`
	Edited   *telegram.Message                    `json:"edited_message"`
	Callback *struct{ Message *telegram.Message } `json:"callback_query"`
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
	request := map[string]any{"offset": c.offset, "limit": 20, "timeout": 18, "allowed_updates": []string{"message", "edited_message", "callback_query"}}
	if e := c.post(ctx, "getUpdates", request, &rows); e != nil {
		return e
	}
	if rows == nil || len(rows) > 20 {
		return errResponse
	}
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

var filePath = regexp.MustCompile("^[[:alnum:]_/-]+[.][[:alnum:]]+$")

func (c *Client) Download(ctx context.Context, id string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var f struct {
		Path string `json:"file_path"`
		Size int64  `json:"file_size"`
	}
	const limit = 5 << 20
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
