package tgwire

import (
	"strings"
	"testing"
)

func TestRich(t *testing.T) {
	for in, want := range map[string]string{
		"**굵게** 와 *기울임* 그리고 ~~삭제~~": "<b>굵게</b> 와 <i>기울임</i> 그리고 <s>삭제</s>",
		"## 제목":                            "<b>제목</b>",
		"`a<b>` & x < y":                   "<code>a&lt;b&gt;</code> &amp; x &lt; y",
		"- 하나\n- 둘":                        "• 하나\n• 둘",
		"[문서](https://a.b/c_d) snake_case": `<a href="https://a.b/c_d">문서</a> snake_case`,
		"```go\nx := a<b && **c**\n```":    "<pre><code class=\"language-go\">x := a&lt;b &amp;&amp; **c**</code></pre>",
		"> 인용\n> 둘째":                       "<blockquote>인용\n둘째</blockquote>",
		"열림 **끝나지 않음":                      "열림 **끝나지 않음",
		"2 * 3 * 4":                        "2 * 3 * 4",
	} {
		if got := Rich(in); got != want {
			t.Errorf("Rich(%q)\n got %q\nwant %q", in, got, want)
		}
	}
	tbl := Rich("| a | b |\n|---|---|\n| 1 | 2 |\n끝")
	if !strings.HasPrefix(tbl, "<pre>| a | b |") || !strings.HasSuffix(tbl, "끝") {
		t.Errorf("table: %q", tbl)
	}
}
