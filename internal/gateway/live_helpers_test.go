package gateway

import "rolex/internal/telegram"

func (g *Engine) scopeForTest() telegram.Scope {
	return telegram.Scope{Bot: "b", Kind: "dm", Chat: 1, Sender: 1}
}
