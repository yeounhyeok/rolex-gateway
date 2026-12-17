package claude

import (
	"context"
	"rolex/internal/backend"
)

var WithAttachment = backend.WithAttachment

func userContent(ctx context.Context, text string) any {
	if block := backend.Attachment(ctx); block != nil {
		return []any{block, map[string]string{"type": "text", "text": text}}
	}
	return text
}
