package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
)

type fileWire interface {
	Upload(context.Context, store.Delivery, *os.Root, string) error
}

// Deliver only with the final, authorized Telegram response. A missing
// acknowledgement is ambiguous. Do not retry or claim the file was sent.
func sendExports(ctx context.Context, root string, d *store.Delivery, wire fileWire, allowed func(context.Context, telegram.Scope) bool) {
	if d.Export == "" || d.ProgressID != 0 {
		return
	}
	const failed = "⚠️ 첨부 전송을 확인하지 못했습니다. 파일당 50MB까지 보낼 수 있습니다. 중복 전송을 피하기 위해 재전송하지 않았습니다.\n"
	if !strings.HasPrefix(d.Export, fmt.Sprintf("%d-", d.Seq)) || filepath.Base(d.Export) != d.Export {
		d.Body = failed + d.Body
		return
	}
	path := filepath.Join(root, "outgoing", d.Export)
	meta, err := os.Lstat(path)
	if err != nil || !meta.IsDir() || meta.Mode().Perm()&0077 != 0 {
		d.Body = failed + d.Body
		return
	}
	dir, err := os.OpenRoot(path)
	if err != nil {
		d.Body = failed + d.Body
		return
	}
	defer dir.Close()
	files, err := os.ReadDir(path)
	if err != nil || len(files) == 0 {
		d.Body = failed + d.Body
		return
	}
	sent := 0
	for _, f := range files {
		if !allowed(ctx, d.Scope) {
			break
		}
		if f.Type().IsRegular() && wire.Upload(ctx, *d, dir, f.Name()) == nil {
			sent++
		}
	}
	fmt.Fprintf(os.Stderr, "seq=%d attachments_confirmed=%d/%d\n", d.Seq, sent, len(files))
	if sent != len(files) {
		d.Body = fmt.Sprintf("📎 %d/%d개 전송 확인 · ", sent, len(files)) + failed + d.Body
	}
}
