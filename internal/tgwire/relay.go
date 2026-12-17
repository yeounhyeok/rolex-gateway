package tgwire

import (
	"context"
	"strings"
)

// VerifyRelay authenticates the reply-only client. Never poll or change webhook state.
func (c *Client) VerifyRelay(ctx context.Context, id int64, name string) error {
	var me struct {
		ID       int64
		Bot      bool `json:"is_bot"`
		Username string
	}
	if id <= 0 || c.botID != id || name == "" || c.post(ctx, "getMe", struct{}{}, &me) != nil || !me.Bot || me.ID != id || !strings.EqualFold(name, me.Username) {
		return errResponse
	}
	return nil
}
