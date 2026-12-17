package tgwire

import (
	"fmt"
	"html"
	"regexp"
	"strings"
)

// Rich turns the markdown an agent writes into Telegram HTML (the same constructs the Hermes
// adapter handles): fenced and inline code, links, headers, bold, italic, strike, quotes, lists,
// pipe tables. Unclosed markers (streaming) stay literal. Code is never modified.
var (
	reFence  = regexp.MustCompile("(?m)^[ \\t]*```([^`\\n]*)\\n([\\s\\S]*?)^[ \\t]*```[ \\t]*$")
	reInline = regexp.MustCompile("`([^`\\n]+)`")
	reLink   = regexp.MustCompile(`\[([^\]\n]+)\]\((https?://[^()\s]*(?:\([^()\s]*\)[^()\s]*)*)\)`)
	reHead   = regexp.MustCompile(`(?m)^#{1,6}[ \t]+(.+?)[ \t]*#*$`)
	reBold   = regexp.MustCompile(`\*\*([^\n]+?)\*\*`)
	reItalic = regexp.MustCompile(`(^|[^\w*])\*([^*\s][^*\n]*?)\*([^\w*]|$)`)
	reUnder  = regexp.MustCompile(`(^|[^\w])_([^_\s][^_\n]*?)_([^\w]|$)`)
	reStrike = regexp.MustCompile(`~~([^\n]+?)~~`)
	reQuote  = regexp.MustCompile(`(?m)^&gt; ?(.*)$`)
	reBullet = regexp.MustCompile(`(?m)^([ \t]*)[-*+] `)
	reRule   = regexp.MustCompile(`(?m)^[ \t]*(?:-[ \t]*){3,}$|^[ \t]*(?:\*[ \t]*){3,}$|^[ \t]*(?:_[ \t]*){3,}$`)
	reTable  = regexp.MustCompile(`(?m)^\|.*\|[ \t]*\n\|[ \t:|-]+\|[ \t]*\n(?:\|.*\|[ \t]*\n?)*`)
)

func Rich(md string) string {
	var stash []string
	keep := func(s string) string {
		stash = append(stash, s)
		return fmt.Sprintf("\x00%d\x00", len(stash)-1)
	}
	t := strings.ReplaceAll(md, "\r\n", "\n")
	t = reFence.ReplaceAllStringFunc(t, func(m string) string {
		g := reFence.FindStringSubmatch(m)
		lang, body := strings.TrimSpace(g[1]), strings.TrimRight(g[2], "\n")
		if lang != "" && !strings.ContainsAny(lang, " \"<>&") {
			return keep(`<pre><code class="language-` + lang + `">` + html.EscapeString(body) + `</code></pre>`)
		}
		return keep("<pre>" + html.EscapeString(body) + "</pre>")
	})
	t = reTable.ReplaceAllStringFunc(t, func(m string) string {
		return keep("<pre>"+html.EscapeString(strings.TrimRight(m, "\n"))+"</pre>") + "\n"
	})
	t = reInline.ReplaceAllStringFunc(t, func(m string) string {
		return keep("<code>" + html.EscapeString(m[1:len(m)-1]) + "</code>")
	})
	t = reLink.ReplaceAllStringFunc(t, func(m string) string {
		g := reLink.FindStringSubmatch(m)
		return keep(`<a href="` + html.EscapeString(g[2]) + `">` + html.EscapeString(g[1]) + `</a>`)
	})
	t = html.EscapeString(t)
	t = strings.NewReplacer("&#34;", `"`, "&#39;", "'").Replace(t)
	t = reHead.ReplaceAllString(t, "<b>$1</b>")
	t = reRule.ReplaceAllString(t, "────────")
	t = reBold.ReplaceAllString(t, "<b>$1</b>")
	t = reItalic.ReplaceAllString(t, "$1<i>$2</i>$3")
	t = reUnder.ReplaceAllString(t, "$1<i>$2</i>$3")
	t = reStrike.ReplaceAllString(t, "<s>$1</s>")
	t = reBullet.ReplaceAllString(t, "$1• ")
	// consecutive quote lines form one blockquote
	lines := strings.Split(t, "\n")
	var out []string
	for i := 0; i < len(lines); i++ {
		if !reQuote.MatchString(lines[i]) {
			out = append(out, lines[i])
			continue
		}
		var q []string
		for ; i < len(lines) && reQuote.MatchString(lines[i]); i++ {
			q = append(q, reQuote.ReplaceAllString(lines[i], "$1"))
		}
		i--
		out = append(out, "<blockquote>"+strings.Join(q, "\n")+"</blockquote>")
	}
	t = strings.Join(out, "\n")
	for i := len(stash) - 1; i >= 0; i-- {
		t = strings.ReplaceAll(t, fmt.Sprintf("\x00%d\x00", i), stash[i])
	}
	return t
}
