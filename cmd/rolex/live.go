package main

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"rolex/internal/gateway"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"sort"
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
func units(s string) int { return len(utf16.Encode([]rune(s))) }

func tokenSize(n int64) string {
	if n < 1024 {
		return fmt.Sprint(n)
	}
	if n >= 1<<20 {
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", float64(n)/(1<<20)), "0"), ".") + "M"
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/1024), ".0") + "k"
}

func answerFooter(d store.Delivery) string {
	model := d.ModelLabel
	if model == "" {
		return ""
	}
	effort := d.Effort
	switch effort {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra":
		if strings.HasPrefix(model, "Antigravity · ") {
			model = strings.TrimSuffix(model, "-"+effort)
		}
	default:
		effort = "자동"
	}
	usage := "—"
	if d.ContextUsed > 0 {
		usage = tokenSize(d.ContextUsed)
		if d.ContextWindow > 0 {
			pct := float64(d.ContextUsed) * 100 / float64(d.ContextWindow)
			percent := strings.TrimSuffix(fmt.Sprintf("%.1f", pct), ".0") + "%"
			if pct < 0.1 {
				percent = "<0.1%"
			}
			usage = percent + " (" + usage + "/" + tokenSize(d.ContextWindow) + ")"
		}
	}
	return model + " · " + effort + " · 컨텍스트 " + usage
}

// Reserve space for the footer on the new final message.
func finalText(body, model string) string {
	const notice = "\n… 텔레그램 길이 제한으로 일부만 표시합니다."
	footer := ""
	if model != "" {
		footer = "\n\n— " + model
		body = strings.TrimRight(body, " \t\r\n")
	}
	budget := 4050 - units(footer)
	if units(body) > budget {
		budget -= units(notice)
		for i, r := range body {
			budget -= utf16.RuneLen(r)
			if budget < 0 {
				body = body[:i] + notice
				break
			}
		}
	}
	return body + footer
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
	progressCleaner
	Send(context.Context, store.Delivery) (int64, error)
	Edit(context.Context, telegram.Scope, int64, string) error
}

// Move a new explanation below intervening chat messages. Keep the previous
// preview until the replacement is confirmed and recorded for final cleanup.
func publishPreview(ctx context.Context, wire liveWire, db *store.Store, l *gateway.Live, body string) bool {
	old := l.Msg
	d := store.Delivery{Scope: l.Scope, Source: l.Source, Seq: l.Seq, Job: l.Job, Body: body, ProgressID: 1}
	id, err := wire.Send(ctx, d)
	if err != nil || id <= 0 || id == l.Source || id == old {
		fmt.Fprintf(os.Stderr, "seq=%d telegram preview send unconfirmed\n", l.Seq)
		return false
	}
	cleanup, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := db.TrackLive(l.Seq, id); err != nil {
		fmt.Fprintf(os.Stderr, "seq=%d could not persist live id\n", l.Seq)
		_ = wire.DeleteProgress(cleanup, l.Scope, id)
		return false
	}
	l.Msg = id
	if old > 0 && old != l.Source {
		if err := wire.DeleteProgress(cleanup, l.Scope, old); err != nil {
			// Leave it pending for cleanProgress after final delivery.
			fmt.Fprintf(os.Stderr, "seq=%d telegram preview cleanup deferred\n", l.Seq)
		} else if err := db.RetireLive(l.Seq, old); err != nil {
			fmt.Fprintf(os.Stderr, "seq=%d could not retire live id\n", l.Seq)
		}
	}
	return true
}

// Each forum shares one edit budget across topics. Allow a quick initial
// burst, then refill gradually. Placeholders and final delivery stay independent.
type liveEdits map[int64]time.Time

func (edits liveEdits) allow(chat int64, now time.Time) bool {
	if chat > 0 {
		return true
	}
	next := edits[chat]
	if next.After(now) {
		return false
	}
	if earliest := now.Add(-16 * time.Second); next.Before(earliest) {
		next = earliest
	}
	edits[chat] = next.Add(4 * time.Second)
	return true
}

const liveGap = time.Second
const liveHeartbeat = 8 * time.Second

func liveProgress(v gateway.LiveView, now time.Time) string {
	var body string
	switch {
	case v.Note != "":
		body = v.Note
	case v.Compacting:
		body = header(v.Tools)
		if strings.TrimSpace(v.Text) != "" {
			body = strings.TrimSuffix(renderLive(v.Tools, v.Text), " ▍") + "\n\n"
		}
		body += "🧠 이전 대화 정리 중"
	default:
		body = renderLive(v.Tools, v.Text)
		if strings.TrimSpace(v.Text) == "" && v.ToolCount > 0 {
			body = header(v.Tools) + "⏳ 도구 호출 후 응답 대기 중"
		}
		if v.Complete {
			body = strings.TrimSuffix(body, " ▍")
		}
	}
	displayJob := v.Job
	if v.Followup {
		displayJob = v.Seq
	}
	if displayJob > 0 {
		phase := "실행 중"
		if v.Followup {
			phase = "백그라운드 후속 처리"
		}
		body = fmt.Sprintf("작업 #%d · %s\n\n%s", displayJob, phase, body)
	}
	if elapsed := now.Sub(v.Started); elapsed >= liveHeartbeat || displayJob > 0 {
		label := "작업 중 · "
		if displayJob > 0 {
			label = ""
		}
		if v.Note != "" {
			label = "대기 중 · "
		}
		body += fmt.Sprintf("\n\n⏱ %s총 %s", label, elapsed.Truncate(time.Second))
		if !v.LastTool.IsZero() && v.Note == "" {
			ago := max(time.Duration(0), now.Sub(v.LastTool)).Truncate(time.Second)
			if ago == 0 {
				body += " · 방금 도구 호출"
			} else {
				body += fmt.Sprintf(" · 마지막 도구 호출 %s 전", ago)
			}
		}
	}
	return body
}

func (edits liveEdits) liveStep(ctx context.Context, g *gateway.Engine, wire liveWire, db *store.Store, owner telegram.Scope, topics map[telegram.Scope]string) {
	now := time.Now()
	turns := g.LiveTurns()
	// Let the longest-waiting topic spend the next shared edit first.
	sort.Slice(turns, func(i, j int) bool { return turns[i].Edited.Before(turns[j].Edited) })
	for _, l := range turns {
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
		v := l.View()
		version, done := v.Version, v.Done
		if l.Scope.Access == "research-owner" {
			v.Tools = publicTools(v.Tools)
			v.Text = sharedPreview(v.Text, v.Complete)
		}
		switch {
		case l.Msg == 0 && !done.IsZero():
			if now.Sub(done) > 2*time.Minute {
				g.LiveDrop(l.Seq)
			}
		case l.Msg == 0:
			body := liveProgress(v, now)
			if !publishPreview(ctx, wire, db, l, body) {
				g.LiveDrop(l.Seq)
				continue
			}
			l.Edited, l.Shown, l.LastBody, l.ShownBlock = now, version, body, v.VisibleBlock()
		case !done.IsZero():
			if now.Sub(done) > 90*time.Second {
				_ = wire.Edit(ctx, l.Scope, l.Msg, "⚠️ 응답이 전달되지 않았습니다. 다시 요청해 주세요.")
				g.LiveDrop(l.Seq)
			}
		case version != l.Shown && now.Sub(l.Edited) >= liveGap || now.Sub(l.Edited) >= liveHeartbeat:
			body := liveProgress(v, now)
			if v.ToolCount > 0 && strings.TrimSpace(v.Text) == "" && !v.Compacting {
				if child, exited := db.ActiveChild(l.Seq); child > 0 {
					phase := "백그라운드 실행 중"
					if exited {
						phase = "명령 종료 · 후속 처리 대기"
					}
					body = strings.Replace(body, "⏳ 도구 호출 후 응답 대기 중", fmt.Sprintf("↳ #%d · %s", child, phase), 1)
				}
			}
			if body == l.LastBody {
				l.Shown = version
				continue
			}
			if !edits.allow(l.Scope.Chat, now) {
				continue
			}
			l.Edited = now
			if block := v.VisibleBlock(); block > l.ShownBlock {
				// Never replay an ambiguous send on the next token or tick.
				l.ShownBlock = block
				if publishPreview(ctx, wire, db, l, body) {
					l.Shown, l.LastBody = version, body
					continue
				}
			}
			if err := wire.Edit(ctx, l.Scope, l.Msg, body); err == nil {
				l.Shown, l.LastBody = version, body
			} else {
				fmt.Fprintln(os.Stderr, "relay live edit failed:", err)
			}
		}
	}
}

// A preview stays silent. Only the final, newly sent reply notifies the
// user and supplies a message ID to the durable outbox.
func sendResponse(ctx context.Context, g *gateway.Engine, wire liveWire, d store.Delivery) (int64, error) {
	prefix := livePrefix(g, d)
	d.Body = finalText(prefix+d.Body, answerFooter(d))
	return wire.Send(ctx, d)
}

func livePrefix(g *gateway.Engine, d store.Delivery) string {
	if d.ProgressID != 0 {
		return ""
	}
	l := g.LiveFor(d.Seq)
	if l == nil || l.Job != d.Job || l.Scope != d.Scope || l.Source != d.Source {
		return ""
	}
	defer g.LiveDrop(d.Seq)
	v := l.View()
	if d.Scope.Access == "research-owner" {
		v.Tools = publicTools(v.Tools)
	}
	prefix := header(v.Tools)
	if v.Job > 0 || v.Followup {
		end := v.Done
		if end.IsZero() {
			end = time.Now()
		}
		phase := "작업 시간"
		if v.Followup {
			phase = "후속 처리"
		}
		prefix += fmt.Sprintf("⏱ %s %s · 도구 %d회\n\n", phase, end.Sub(v.Started).Truncate(time.Second), v.ToolCount)
	}
	return prefix
}

type progressCleaner interface {
	DeleteProgress(context.Context, telegram.Scope, int64) error
}

// Only run after Deliver committed the new reply ID. A failed cleanup is
// never treated as a failed answer and cannot cause another send.
func cleanProgress(ctx context.Context, db *store.Store, wire progressCleaner, d store.Delivery, final int64) {
	ids, err := db.AnswerProgress(d, final)
	if err != nil {
		fmt.Fprintln(os.Stderr, "telegram progress lookup failed")
		return
	}
	for _, id := range ids {
		if err := wire.DeleteProgress(ctx, d.Scope, id); err != nil {
			fmt.Fprintf(os.Stderr, "seq=%d telegram progress cleanup failed\n", d.Seq)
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

var credentialFragment = regexp.MustCompile(`(?i)\b(?:sk-|gh[pousr]_|github_pat_|xox[baprs]-|AKIA)[a-z0-9_-]+`)

func sharedPreview(text string, complete bool) string {
	// Hold an unfinished token across edits so partial credentials cannot flash.
	if sensitiveReply.MatchString(text) || hiddenPreview.MatchString(text) {
		return ""
	}
	if !complete {
		i := strings.LastIndexAny(text, " \t\n。！？")
		if i < 0 {
			return ""
		}
		text = text[:i]
	}
	if credentialFragment.MatchString(text) {
		return ""
	}
	return text
}
