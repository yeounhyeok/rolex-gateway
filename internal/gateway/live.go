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
	Seq, Source, Job int64
	Followup         bool
	toolCount        int
	Scope            telegram.Scope
	Started          time.Time
	Msg              int64
	Edited           time.Time
	Shown            int
	ShownBlock       int // last visible text block handled by the delivery goroutine
	LastBody         string
	compacting       bool
	complete         bool
	lastTool         time.Time
	mu               sync.Mutex
	tools            []string
	text             strings.Builder
	blockStart       int
	gap              bool
	version          int
	done             time.Time
	Note             string // shown instead of the thinking placeholder while queued
	closed           string // final text for a turn that will never answer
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

// Only release a completed message that matches the currently streamed text.
// The provider's final text is never appended again or used as a tool label.
func (l *Live) completeText(text string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if text != "" && !l.complete && strings.HasSuffix(l.text.String(), text) {
		l.complete = true
		l.gap = true
		l.version++
	}
}

func (l *Live) add(s string) {
	if s == "" {
		return
	}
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
		l.lastTool = time.Now()
		l.toolCount++
		l.tools = append(l.tools, line)
		if len(l.tools) > 40 {
			l.tools = l.tools[len(l.tools)-40:]
		}
		l.gap = l.text.Len() > 0
	} else {
		l.complete = false
		if l.gap {
			l.text.WriteString("\n\n")
			l.blockStart = l.text.Len()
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

// Copy text and its completion flag under one lock so a new, unfinished
// token cannot be rendered with the previous message's completion flag.
type LiveView struct {
	Seq, Job                int64
	Followup                bool
	ToolCount               int
	Tools                   []string
	Text, Note              string
	blockStart              int
	Complete, Compacting    bool
	Version                 int
	Started, LastTool, Done time.Time
}

func (l *Live) View() LiveView {
	l.mu.Lock()
	defer l.mu.Unlock()
	return LiveView{Seq: l.Seq, Job: l.Job, Followup: l.Followup, ToolCount: l.toolCount, Tools: append([]string(nil), l.tools...), Text: l.text.String(), Note: l.Note,
		Complete: l.complete, Compacting: l.compacting, Version: l.version, blockStart: l.blockStart,
		Started: l.Started, LastTool: l.lastTool, Done: l.done}
}

// VisibleBlock identifies a provider text block by its one-based byte offset.
// Apply audience filtering to Text first. A held-back word, tool or clock
// update must not bump the previous explanation to the bottom of the chat.
func (v LiveView) VisibleBlock() int {
	if v.Note != "" || len(v.Text) <= v.blockStart || strings.TrimSpace(v.Text[v.blockStart:]) == "" {
		return 0
	}
	return v.blockStart + 1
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
	if _, busy := g.active[lane{in.Scope.SessionScope(), 0}]; busy {
		note = queuedNote
	}
	g.live[a.Seq] = &Live{Seq: a.Seq, Source: in.MessageID, Scope: in.Scope, Started: time.Now(), Note: note}
}

// closeQueued retires queued notices of a scope after /stop (g.mu held).
func (g *Engine) closeQueued(s telegram.Scope) {
	session := s.SessionScope()
	for _, l := range g.live {
		if l.Scope.SessionScope() == session && l.NoteText() != "" {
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
func (g *Engine) startLive(t store.Turn, started time.Time) *Live {
	if g.live == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if l := g.live[t.Seq]; l != nil { // a queued notice becomes the thinking message
		l.mu.Lock()
		l.Note, l.closed, l.Started = "", "", started
		l.version++
		l.mu.Unlock()
		return l
	}
	l := &Live{Seq: t.Seq, Source: t.Source, Job: t.Job, Followup: t.Followup, Scope: t.Scope, Started: started}
	g.live[t.Seq] = l
	return l
}
