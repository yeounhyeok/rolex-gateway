// Package backend defines the native CLI boundary. A stream has one sender;
// cancelling its context interrupts the current turn. Never retry a lost result.
package backend

import (
	"context"
	"encoding/json"
	"errors"
)

type Result struct {
	ContextWindow int64             `json:"-"` // full usable window, before the auto-compact threshold
	LastUsage     json.RawMessage   `json:"-"` // one Claude or agy call, never its aggregate
	Retained      map[[32]byte]bool `json:"-"` // exact Codex inputs surviving compaction
	Model         string            `json:"-"` // from the final assistant event or the verified RPC thread
	Compacted     bool              `json:"-"`
	Text          string            `json:"result"`
	Usage         json.RawMessage   `json:"usage"`
}
type Stream interface {
	Send(context.Context, string, func(string)) (Result, error)
	Close()
}

const (
	ContextCap     = 252 * 1024
	CompactPercent = 75
	CompactAt      = ContextCap * CompactPercent / 100
	ToolMark       = "\uE000"
	CompactStart   = "\uE001compact"
	CompactEnd     = "\uE001ready"
)

var ErrAccount = errors.New("native account not verified")
var ErrProtocol = errors.New("unconfirmed native turn")

// Provider completion events travel separately from untrusted streamed text.
// A model cannot end the partial-word holdback by printing a marker.
type textCompleteKey struct{}

func WithTextComplete(ctx context.Context, fn func(string)) context.Context {
	return context.WithValue(ctx, textCompleteKey{}, fn)
}

func TextComplete(ctx context.Context, text string) {
	if fn, _ := ctx.Value(textCompleteKey{}).(func(string)); fn != nil && text != "" {
		fn(text)
	}
}

type localKey struct{}

func WithLocalOnly(ctx context.Context, local bool) context.Context {
	return context.WithValue(ctx, localKey{}, local)
}
func LocalOnly(ctx context.Context) bool { v, _ := ctx.Value(localKey{}).(bool); return v }

// Code is a local category only, never CLI stderr, model text or tool input.
type Failure struct{ Code string }

func (e *Failure) Error() string { return ErrProtocol.Error() + ": " + e.Code }
func (e *Failure) Unwrap() error { return ErrProtocol }
