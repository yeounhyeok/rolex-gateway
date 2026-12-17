package tgwire

import (
	"context"
	"encoding/json"
	"errors"
	"math"

	"rolex/internal/store"
	"rolex/internal/telegram"
)

// PollOnce long-polls a single batch and returns the number consumed, including
// durable duplicates and ignored non-message updates. Pass Engine.Consume for durable rejection. Any
// ingest error (even telegram.Denied for a message) stops at that update.
//
// The NEXT request confirms only the consumed prefix. A fresh client starts at
// offset zero to fetch Telegram's earliest unconfirmed update. If we crash after
// commit but before confirmation, Store.Accept deduplicates by (bot, update_id).
func (c *Client) PollOnce(ctx context.Context, ingest func(telegram.Update) (store.Action, error)) (int, error) {
	if ingest == nil {
		return 0, errors.New("missing Telegram ingest callback")
	}
	if !c.poll.TryLock() {
		return 0, errors.New("Telegram poll already active")
	}
	defer c.poll.Unlock()

	const limit = 50
	request := map[string]any{
		"offset": c.offset, "limit": limit, "timeout": 20,
		"allowed_updates": []string{"message"},
	}
	var batch []struct {
		ID      *int64          `json:"update_id"`
		Message json.RawMessage `json:"message"`
	}
	if err := c.post(ctx, "getUpdates", request, &batch); err != nil {
		return 0, err
	}
	if batch == nil || len(batch) > limit {
		return 0, errResponse
	}
	// Validate ordering before acknowledging anything. Gaps are legitimate.
	for i, u := range batch {
		if u.ID == nil || *u.ID < 0 || *u.ID == math.MaxInt64 || i > 0 && *u.ID <= *batch[i-1].ID {
			return 0, errResponse
		}
	}
	consumed := 0
	for _, u := range batch {
		if *u.ID < c.offset {
			continue
		}
		if err := ctx.Err(); err != nil {
			return consumed, err
		}
		// An absent message is a different update kind. An explicit null or
		// malformed message is not safe to silently acknowledge.
		if u.Message != nil {
			var m *telegram.Message
			if json.Unmarshal(u.Message, &m) != nil || m == nil {
				return consumed, errResponse
			}
			if _, err := ingest(telegram.Update{ID: *u.ID, Message: m}); err != nil {
				return consumed, err
			}
		}
		c.offset = *u.ID + 1
		consumed++
	}
	return consumed, nil
}
