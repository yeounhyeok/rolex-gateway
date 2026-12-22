package main

import (
	"rolex/internal/gateway"
	"rolex/internal/store"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestModelFooter(t *testing.T) {
	const model = "Claude Sonnet 5.5"
	const suffix = "\n\n— " + model
	for _, body := range []string{"결과\n", strings.Repeat("😀", 2100), header([]string{"🔧 Bash"}) + strings.Repeat("가", 5000)} {
		s := finalText(body, model)
		if !strings.HasSuffix(s, suffix) || strings.Count(s, model) != 1 || units(s) > 4050 || !utf8.ValidString(s) || strings.Contains(s, "�") {
			t.Fatal("missing or clipped model", units(s))
		}
	}
	if finalText("ok\n", "") != "ok\n" || finalText("ok\n", model) != "ok"+suffix {
		t.Fatal("unexpected formatting")
	}
}

func TestAnswerFooter(t *testing.T) {
	for _, tc := range []struct {
		d    store.Delivery
		want string
	}{
		{store.Delivery{ModelLabel: "Codex · GPT-6.3-Astra", Effort: "xhigh", ContextUsed: 129024, ContextWindow: 258048}, "Codex · GPT-6.3-Astra · xhigh · 컨텍스트 50% (126k/252k)"},
		{store.Delivery{ModelLabel: "Antigravity · gemini-4-hydrogen-high", Effort: "high", ContextUsed: 206438, ContextWindow: 258048}, "Antigravity · gemini-4-hydrogen · high · 컨텍스트 80% (201.6k/252k)"},
		{store.Delivery{ModelLabel: "Claude Sonnet 5.5", Effort: "max", ContextUsed: 5679, ContextWindow: 258048}, "Claude Sonnet 5.5 · max · 컨텍스트 2.2% (5.5k/252k)"},
		{store.Delivery{ModelLabel: "Anthropic API · Opus 5.5", Effort: "medium", ContextUsed: 24, ContextWindow: 258048}, "Anthropic API · Opus 5.5 · medium · 컨텍스트 <0.1% (24/252k)"},
		{store.Delivery{ModelLabel: "Claude Sonnet", Effort: "low", ContextUsed: 894}, "Claude Sonnet · low · 컨텍스트 894"},
		{store.Delivery{ModelLabel: "Claude Sonnet", ContextWindow: 258048}, "Claude Sonnet · 자동 · 컨텍스트 —"},
		{store.Delivery{Effort: "high", ContextWindow: 258048}, ""},
	} {
		got := answerFooter(tc.d)
		if got != tc.want {
			t.Fatalf("got %q want %q", got, tc.want)
		}
		text := finalText(strings.Repeat("😀", 3500), got)
		if units(text) > 4050 || !strings.HasSuffix(text, tc.want) || !utf8.ValidString(text) {
			t.Fatal("lost footer on long message")
		}
	}
}

func TestLiveRender(t *testing.T) {
	now := time.Now()
	wait := liveProgress(gateway.LiveView{Started: now, ToolCount: 1, Tools: []string{"🔧 Bash"}}, now)
	if strings.Contains(wait, placeholder) || !strings.Contains(wait, "도구 호출 후 응답 대기") {
		t.Fatal(wait)
	}
	tools := []string{"🔧 Bash: hostname"}
	if got := renderLive(tools, ""); got != "🔧 Bash: hostname\n\n"+placeholder {
		t.Fatalf("placeholder %q", got)
	}
	long := strings.Repeat("가", 5000)
	for _, s := range []string{renderLive(tools, long), finalText(header(tools)+long, "Claude Sonnet 5.5")} {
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
		if sharedPreview(x, false) != "" || sharedPreview(x, true) != "" {
			t.Fatal("credential or path in preview")
		}
	}
	if got := sharedPreview("작업 도중 sk-abc", false); got != "작업 도중" || sharedPreview("작업 도중 sk-abc", true) != "" {
		t.Fatal("unfinished token visible")
	}
	if labels := publicTools([]string{"🔧 Bash", "🔧 Bash: secret", "raw output"}); len(labels) != 1 || labels[0] != "🔧 Bash" {
		t.Fatal("unknown label")
	}
}

func TestPreviewSchedule(t *testing.T) {
	now := time.Now()
	l := gateway.LiveView{Started: now.Add(-liveHeartbeat)}
	if got := liveProgress(l, now); !strings.Contains(got, "작업 중 · 총 8s") {
		t.Fatal(got)
	}
	edits := liveEdits{}
	n := 0
	for i := 0; i < 60; i++ {
		when := now.Add(time.Duration(i) * liveGap)
		if edits.allow(-1, when) {
			n++
		} else if i < 4 {
			t.Fatal("initial burst blocked")
		}
		if !edits.allow(1, when) {
			t.Fatal("forum edits affected DM")
		}
	}
	if n > 19 || n < 15 {
		t.Fatal(n)
	}
}

func TestPreviewCompletion(t *testing.T) {
	now := time.Now()
	for _, body := range []string{"확인한 뒤 채택하겠습니다.", "완료", "검증 중", "Finished without punctuation"} {
		if got := sharedPreview(body, true); got != body {
			t.Errorf("truncated %q", got)
		}
		if got := sharedPreview(body, false); got == body {
			t.Errorf("premature %q", got)
		}
		v := gateway.LiveView{Text: body, Complete: true, Started: now.Add(-340 * time.Second), LastTool: now.Add(-48 * time.Second)}
		got := liveProgress(v, now)
		if !strings.HasPrefix(got, body+"\n\n") || strings.Contains(got, "▍") || !strings.Contains(got, "총 5m40s · 마지막 도구 호출 48s 전") {
			t.Fatal(got)
		}
	}
}
