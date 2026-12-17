package gateway

import (
	"rolex/internal/backend"
	"rolex/internal/backend/claude"
	"testing"
)

func TestLiveAccumulates(t *testing.T) {
	g := &Engine{live: map[int64]*Live{}}
	l := g.startLive(5, 9, g.scopeForTest())
	l.add("앞")
	l.add(claude.ToolMark + "🔧 Bash: ls")
	l.add("뒤")
	tools, text, v, done := l.View()
	if len(tools) != 1 || text != "앞\n\n뒤" || v != 3 || !done.IsZero() {
		t.Fatalf("%v %q %d", tools, text, v)
	}
	l.add(backend.CompactStart)
	if !l.Compacting() {
		t.Fatal("missing compact notice")
	}
	l.add(backend.CompactEnd)
	if l.Compacting() {
		t.Fatal("stale compact notice")
	}
	if got, body, version, _ := l.View(); body != text || len(got) != len(tools) || version != v+2 {
		t.Fatal("progress leaked into content")
	}
	l.finish()
	if _, _, _, d := g.LiveFor(5).View(); d.IsZero() {
		t.Fatal("not finished")
	}
	g.LiveDrop(5)
	if g.LiveFor(5) != nil {
		t.Fatal("not dropped")
	}
	if (&Engine{}).startLive(1, 1, g.scopeForTest()) != nil {
		t.Fatal("live must stay off by default")
	}
}
