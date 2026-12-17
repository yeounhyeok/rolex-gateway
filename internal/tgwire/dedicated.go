package tgwire

import (
	"context"
	"strings"
)

// VerifyDedicated never sets/deletes a webhook or consumes an update. A local
// operator must separately attest that no other consumer owns this test bot.
func (c *Client) VerifyDedicated(ctx context.Context, id int64, name string) error {
	if id <= 0 || c.botID != id || name == "" || strings.EqualFold(name, "hermes_rolex_bot") {
		return errResponse
	}
	var me struct {
		ID       int64
		Bot      bool `json:"is_bot"`
		Username string
	}
	if c.post(ctx, "getMe", struct{}{}, &me) != nil || me.ID != id || !me.Bot || !strings.EqualFold(me.Username, name) {
		return errResponse
	}
	var hook struct {
		URL     *string
		Pending *int `json:"pending_update_count"`
	}
	if c.post(ctx, "getWebhookInfo", struct{}{}, &hook) != nil || hook.URL == nil || *hook.URL != "" || hook.Pending == nil || *hook.Pending < 0 {
		return errResponse
	}
	return nil
}
