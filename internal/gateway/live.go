package gateway

import (
	"rolex/internal/backend"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"sync"
	"time"
)

// Live is the in-memory view of one running chat turn. Nothing here is a source of truth:
// the durable outbox still carries the final answer. Only the delivery goroutine touches Msg/Edited.
type Live struct {
	Seq, Source int64
	Scope       telegram.Scope
	Started     time.Time
	Msg         int64
	Edited      time.Time
	Shown       int
	LastBody    string
	compacting  bool
	mu          sync.Mutex
	tools       []string
	text        strings.Builder
	gap         bool
	version     int
	done        time.Time
	Note        string // shown instead of the thinking placeholder while queued
	closed      string // final text for a turn that will never answer
}

// Note returns the queued notice, or "" once the turn started.
func (l *Live) Elapsed(now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return now.Sub(l.Started)
}
func (l *Live) NoteText() string { l.mu.Lock(); defer l.mu.Unlock(); return l.Note }

// ClosedText returns the final notice of a merged, stopped or interrupted turn.
func (l *Live) ClosedText() string { l.mu.Lock(); defer l.mu.Unlock(); return l.closed }
func (l *Live) close(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed == "" {
		l.closed = s
	}
}

func (l *Live) Compacting() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.compacting
}

func (l *Live) add(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if s == backend.CompactStart || s == backend.CompactEnd {
		active := s == backend.CompactStart
		if active != l.compacting {
			l.compacting = active
			l.version++
		}
		return
	}
	// A real delta also retires the notice if a provider omitted its end event.
	l.compacting = false
	if line, ok := strings.CutPrefix(s, backend.ToolMark); ok {
		l.tools = append(l.tools, line)
		if len(l.tools) > 40 {
			l.tools = l.tools[len(l.tools)-40:]
		}
		l.gap = l.text.Len() > 0
	} else {
		if l.gap {
			l.text.WriteString("\n\n")
			l.gap = false
		}
		l.text.WriteString(s)
	}
	l.version++
}
func (l *Live) finish() {
	l.mu.Lock()
	l.done = time.Now()
	l.mu.Unlock()
}

// View returns the tool lines, streamed text, version and completion time.
func (l *Live) View() (tools []string, text string, version int, done time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.tools...), l.text.String(), l.version, l.done
}

// LiveTurns lists active or just-finished chat turns (empty unless EnableLive was used).
func (g *Engine) LiveTurns() []*Live {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []*Live
	for _, l := range g.live {
		out = append(out, l)
	}
	return out
}
func (g *Engine) LiveFor(seq int64) *Live {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.live[seq]
}
func (g *Engine) LiveDrop(seq int64) {
	g.mu.Lock()
	delete(g.live, seq)
	g.mu.Unlock()
}

const queuedNote = "⏳ 앞선 답변이 끝나면 처리합니다. /now 를 보내면 이 질문으로 바로 넘어갑니다."

// noteQueued is called with g.mu held right after a chat message was stored.
func (g *Engine) noteQueued(in telegram.Input, a store.Action) {
	if g.live == nil || a.Duplicate || !a.Queued || a.Stop || in.Command != "" || a.Job != 0 {
		return
	}
	note := "⏳ 요청을 접수했습니다. 실행 순서를 기다리고 있습니다."
	if _, busy := g.active[lane{in.Scope, 0}]; busy {
		note = queuedNote
	}
	g.live[a.Seq] = &Live{Seq: a.Seq, Source: in.MessageID, Scope: in.Scope, Started: time.Now(), Note: note}
}

// closeQueued retires queued notices of a scope after /stop (g.mu held).
func (g *Engine) closeQueued(s telegram.Scope) {
	for _, l := range g.live {
		if l.Scope == s && l.NoteText() != "" {
			l.close("⛔ 중단되었습니다.")
		}
	}
}

// closeLive retires one live message with a final notice.
func (g *Engine) closeLive(seq int64, note string) {
	g.mu.Lock()
	l := g.live[seq]
	g.mu.Unlock()
	if l != nil {
		l.close(note)
	}
}
func (g *Engine) startLive(seq, src int64, s telegram.Scope) *Live {
	if g.live == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if l := g.live[seq]; l != nil { // a queued notice becomes the thinking message
		l.mu.Lock()
		l.Note, l.closed, l.Started = "", "", time.Now()
		l.version++
		l.mu.Unlock()
		return l
	}
	l := &Live{Seq: seq, Source: src, Scope: s, Started: time.Now()}
	g.live[seq] = l
	return l
}
