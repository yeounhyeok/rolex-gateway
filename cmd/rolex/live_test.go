package main

import (
	"strings"
	"testing"
)

func TestLiveRender(t *testing.T) {
	tools := []string{"🔧 Bash: hostname"}
	if got := renderLive(tools, ""); got != "🔧 Bash: hostname\n\n"+placeholder {
		t.Fatalf("placeholder %q", got)
	}
	long := strings.Repeat("가", 5000)
	for _, s := range []string{renderLive(tools, long), fit(header(tools) + long)} {
		if units(s) > 4050 || !strings.HasPrefix(s, "🔧 Bash") && !strings.HasPrefix(s, "…") {
			t.Fatalf("unfit %d", units(s))
		}
	}
	many := make([]string, 12)
	for i := range many {
		many[i] = "🔧 Read: x"
	}
	if h := header(many); !strings.HasPrefix(h, "(앞선 도구 4개 생략)") || strings.Count(h, "🔧") != 8 {
		t.Fatalf("header %q", h)
	}
}
