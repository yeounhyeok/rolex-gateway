package main

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"rolex/internal/gateway"
	"rolex/internal/store"
	"rolex/internal/telegram"

	"strings"
	"time"
	"unicode/utf16"
)

func keys(m map[telegram.Scope]string) []telegram.Scope {
	out := make([]telegram.Scope, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

const placeholder = "💭 생각 중…"

// header lists the most recent tool calls above the answer, like the Hermes DM.
func header(tools []string) string {
	if len(tools) == 0 {
		return ""
	}
	var grouped []string
	for i := 0; i < len(tools); {
		j := i + 1
		for j < len(tools) && tools[j] == tools[i] {
			j++
		}
		label := tools[i]
		if j-i > 1 {
			label = fmt.Sprintf("%s × %d", label, j-i)
		}
		grouped = append(grouped, label)
		i = j
	}
	tools = grouped
	skipped := 0
	if len(tools) > 8 {
		skipped, tools = len(tools)-8, tools[len(tools)-8:]
	}
	h := strings.Join(tools, "\n")
	if skipped > 0 {
		h = fmt.Sprintf("(앞선 도구 %d개 생략)\n", skipped) + h
	}
	return h + "\n\n"
}
func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
func units(s string) int { return len(utf16.Encode([]rune(s))) }

// fit keeps the head (tool lines) and drops from the front of the body when over Telegram's limit.
func fit(s string) string {
	const limit = 4000
	if units(s) <= limit {
		return s
	}
	r := []rune(s)
	for units("…"+string(r)) > limit-20 && len(r) > 100 {
		r = r[100:]
	}
	return "…" + string(r) + "\n… 길이 제한으로 앞부분을 줄였습니다."
}
func renderLive(tools []string, text string) string {
	if strings.TrimSpace(text) == "" {
		return header(tools) + placeholder
	}
	h := header(tools)
	r := []rune(text)
	for units(h+"…"+string(r)+" ▍") > 3900 && len(r) > 100 {
		r = r[100:]
	}
	if len(r) < len([]rune(text)) {
		return h + "…" + string(r) + " ▍"
	}
	return h + text + " ▍"
}

// liveStep runs on the delivery goroutine only: it creates, edits and retires live messages.
// A failed edit never retries in a tight loop and never changes what the durable outbox sends.
type liveWire interface {
	Send(context.Context, store.Delivery) (int64, error)
	Edit(context.Context, telegram.Scope, int64, string) error
}

func liveStep(ctx context.Context, g *gateway.Engine, wire liveWire, db *store.Store, owner telegram.Scope, topics map[telegram.Scope]string) {
	now := time.Now()
	for _, l := range g.LiveTurns() {
		if l.Scope != owner && (!allowedForum(l.Scope, topics) || !g.AudienceOK(ctx, l.Scope)) {
			g.LiveDrop(l.Seq)
			continue
		}
		if note := l.ClosedText(); note != "" {
			if l.Msg > 0 {
				_ = wire.Edit(ctx, l.Scope, l.Msg, note)
			}
			g.LiveDrop(l.Seq)
			continue
		}
		tools, text, version, done := l.View()
		if l.Scope.Access == "research-owner" {
			tools = publicTools(tools)
			text = sharedPreview(text)
		}
		gap := 1200 * time.Millisecond
		if l.Scope.Kind == "topic" {
			gap = 3 * time.Second
		}
		switch {
		case l.Msg == 0 && !done.IsZero():
			if now.Sub(done) > 2*time.Minute {
				g.LiveDrop(l.Seq)
			}
		case l.Msg == 0:
			id, err := wire.Send(ctx, store.Delivery{Scope: l.Scope, Source: l.Source, Body: first(l.NoteText(), renderLive(tools, text)), ProgressID: 1})
			if err != nil || id <= 0 {
				fmt.Fprintln(os.Stderr, "relay live placeholder failed:", err)
				g.LiveDrop(l.Seq)
				continue
			}
			l.Msg, l.Edited, l.Shown = id, now, version
			if err := db.TrackLive(l.Seq, id); err != nil {
				fmt.Fprintln(os.Stderr, "could not persist live id")
			}
		case !done.IsZero():
			if now.Sub(done) > 90*time.Second {
				_ = wire.Edit(ctx, l.Scope, l.Msg, "⚠️ 응답이 전달되지 않았습니다. 다시 요청해 주세요.")
				g.LiveDrop(l.Seq)
			}
		case version != l.Shown && now.Sub(l.Edited) >= gap:
			l.Edited = now
			if err := wire.Edit(ctx, l.Scope, l.Msg, renderLive(tools, text)); err == nil {
				l.Shown = version
			} else {
				fmt.Fprintln(os.Stderr, "relay live edit failed:", err)
			}
		}
	}
}

// Whitelist progress labels before rendering them to a multi-user chat.
// A private-use marker in model text must not act as trusted tool metadata.
func publicTools(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		switch line {
		case "🔧 Bash", "🔧 Shell", "🔧 Read", "🔧 Edit", "🔧 Write", "🔧 Glob", "🔧 Grep", "🔧 NotebookEdit", "🔧 WebFetch", "🔧 WebSearch", "🔧 TodoWrite", "🔧 도구 실행":
			out = append(out, line)
		}
	}
	return out
}

var hiddenPreview = regexp.MustCompile("(?i)(/home/|/root/|/tmp/|[~]/|[.]env|[.]ssh|password|passwd|secret|token|bearer|authorization|api[_ -]?key|비밀번호|인증키|개인키|-----BEGIN|[a-z0-9_=-]{24,}|```)")

func sharedPreview(text string) string {
	// Hold an unfinished token across edits so partial credentials cannot flash.
	if sensitiveReply.MatchString(text) || hiddenPreview.MatchString(text) {
		return ""
	}
	i := strings.LastIndexAny(text, " \t\n。！？")
	if i < 0 {
		return ""
	}
	return text[:i]
}
