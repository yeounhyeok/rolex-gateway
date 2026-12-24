package gateway

import (
	"rolex/internal/backend"
	"rolex/internal/backend/claude"
	"rolex/internal/store"
	"testing"
	"time"
)

func TestLiveAccumulates(t *testing.T) {
	g := &Engine{live: map[int64]*Live{}}
	l := g.startLive(store.Turn{Seq: 5, Source: 9, Scope: g.scopeForTest()}, time.Now())
	l.add("앞")
	l.add(claude.ToolMark + "🔧 Bash: ls")
	l.add("뒤")
	view := l.View()
	tools, text, v, done := view.Tools, view.Text, view.Version, view.Done
	if len(tools) != 1 || text != "앞\n\n뒤" || v != 3 || !done.IsZero() {
		t.Fatalf("%v %q %d", tools, text, v)
	}
	l.add(backend.CompactStart)
	if !l.View().Compacting {
		t.Fatal("missing compact notice")
	}
	l.add(backend.CompactEnd)
	if l.View().Compacting {
		t.Fatal("stale compact notice")
	}
	if x := l.View(); x.Text != text || len(x.Tools) != len(tools) || x.Version != v+2 {
		t.Fatal("progress leaked into content")
	}
	l.finish()
	if g.LiveFor(5).View().Done.IsZero() {
		t.Fatal("not finished")
	}
	g.LiveDrop(5)
	if g.LiveFor(5) != nil {
		t.Fatal("not dropped")
	}
	if (&Engine{}).startLive(store.Turn{Seq: 1, Source: 1, Scope: g.scopeForTest()}, time.Now()) != nil {
		t.Fatal("live must stay off by default")
	}
}

func TestLiveCompletedMessage(t *testing.T) {
	l := &Live{}
	l.add("확인한 뒤 ")
	l.add("채택하겠습니다.")
	l.completeText("stale block")
	if l.View().Complete {
		t.Fatal("wrong provider block released the tail")
	}
	l.completeText("확인한 뒤 채택하겠습니다.")
	l.add(backend.ToolMark + "🔧 Shell")
	a := l.View()
	if !a.Complete || a.LastTool.IsZero() || a.Version != 4 || a.Text != "확인한 뒤 채택하겠습니다." {
		t.Fatal(a)
	}
	l.add("다음")
	b := l.View()
	if b.Complete || b.Text != a.Text+"\n\n다음" || b.Version != 5 {
		t.Fatal(b)
	}
	l.completeText("다음")
	l.add("새 발췌")
	if l.View().Complete || l.View().Text != b.Text+"\n\n새 발췌" {
		t.Fatal(l.View())
	}
}

func TestVisibleBlockTracksExplanations(t *testing.T) {
	l := &Live{}
	l.add(backend.ToolMark + "🔧 Bash")
	if l.View().VisibleBlock() != 0 {
		t.Fatal("tool-only preview")
	}
	l.add("첫 설명")
	first := l.View().VisibleBlock()
	l.add("\n\n이어지는 문단")
	l.completeText("첫 설명\n\n이어지는 문단")
	if first == 0 || l.View().VisibleBlock() != first {
		t.Fatal("a paragraph or completion split the same message")
	}
	l.add("다음")
	v := l.View()
	if v.VisibleBlock() <= first {
		t.Fatal("two messages without a tool were combined")
	}
	v.Text = "첫 설명\n\n이어지는 문단\n" // last partial word withheld by group filter
	if v.VisibleBlock() != 0 {
		t.Fatal("invisible block bumped the previous explanation")
	}
}
