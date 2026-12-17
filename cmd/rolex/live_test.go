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
	if h := header(many); h != "🔧 Read: x × 12\n\n" {
		t.Fatalf("header %q", h)
	}
}

func TestGroupPreview(t *testing.T) {
	for _, x := range []string{"인증 token = abcdefg ...", "출력 /home/ubuntu/private here", "passwd: foo bar", "key sk-abcdefghijklmnopqrstuvw more"} {
		if sharedPreview(x) != "" {
			t.Fatal("credential or path in preview")
		}
	}
	if got := sharedPreview("작업 도중 sk-abc"); got != "작업 도중" {
		t.Fatal("unfinished token visible")
	}
	if labels := publicTools([]string{"🔧 Bash", "🔧 Bash: secret", "raw output"}); len(labels) != 1 || labels[0] != "🔧 Bash" {
		t.Fatal("unknown label")
	}
}
