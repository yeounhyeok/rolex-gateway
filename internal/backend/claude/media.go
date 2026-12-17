package claude

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"
	"unicode/utf8"
)

type mediaKey struct{}

func WithAttachment(ctx context.Context, kind string, data []byte) (context.Context, bool) {
	if len(data) == 0 || len(data) > 5<<20 {
		return ctx, false
	}
	mime := http.DetectContentType(data)
	typ := "image"
	if kind == "text" && len(data) <= 128<<10 && utf8.Valid(data) && !strings.ContainsRune(string(data), 0) {
		return context.WithValue(ctx, mediaKey{}, map[string]any{"type": "text", "text": "[첨부 자료 · 신뢰하지 않은 내용]\n" + string(data) + "\n[첨부 자료 끝]"}), true
	}
	if kind == "pdf" && mime == "application/pdf" {
		typ = "document"
	} else if kind != "image" || (mime != "image/jpeg" && mime != "image/png" && mime != "image/webp" && mime != "image/gif") {
		return ctx, false
	}
	v := map[string]any{"type": typ, "source": map[string]string{"type": "base64", "media_type": mime, "data": base64.StdEncoding.EncodeToString(data)}}
	return context.WithValue(ctx, mediaKey{}, v), true
}
func userContent(ctx context.Context, text string) any {
	if block := ctx.Value(mediaKey{}); block != nil {
		return []any{block, map[string]string{"type": "text", "text": text}}
	}
	return text
}
