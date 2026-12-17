package tgwire

import (
	"context"
	"rolex/internal/telegram"
)

const probeText = "운혁 님, ROLEX Gateway의 개인 DM 발신 테스트입니다. 기존 헤르메스가 계속 수신 중입니다. 답장하지 않으셔도 됩니다."

// ProbeOwner is a fixed, standalone notification, never a fallback for Send.
// Caller checks the owner ACL and durably reserves one attempt before entry.
func (c *Client) ProbeOwner(ctx context.Context, owner, bot int64) (int64, error) {
	if owner <= 0 || bot <= 0 || owner == bot {
		return 0, errResponse
	}
	var sent telegram.Message
	if err := c.post(ctx, "sendMessage", map[string]any{"chat_id": owner, "text": probeText, "disable_notification": false, "protect_content": true, "allow_paid_broadcast": false}, &sent); err != nil {
		return 0, err
	}
	if sent.ID <= 0 || sent.From.ID != bot || !sent.From.Bot || sent.Chat.ID != owner || sent.Chat.Type != "private" || sent.Topic || sent.Thread != 0 || sent.Reply != nil || sent.Text != probeText {
		return 0, errResponse
	}
	return sent.ID, nil
}
