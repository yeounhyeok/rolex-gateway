package gateway

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"rolex/internal/backend"
	"rolex/internal/telegram"
)

// Subscription balances belong to the operator. Do not send them to a
// shared chat even when the request comes from the operator.
func (g *Engine) canReadLimits(s telegram.Scope) bool {
	return g.Limits != nil && g.routing && g.privateOperator(s)
}
func (g *Engine) privateOperator(s telegram.Scope) bool {
	if g.history == nil || s.Profile != "main" {
		return false
	}
	o := g.history.reader.Owner
	return s.Bot == o.Bot && s.Sender == o.Sender && (s == o || s.Kind == "topic" && s.Access == "forum-owner")
}

func (g *Engine) QuotaMenu(ctx context.Context, scope telegram.Scope, seq int64, resets bool) (telegram.Menu, error) {
	if !g.canReadLimits(scope) || !g.policy().Allows(scope, true) || g.admit == nil || !g.admit(scope) {
		return telegram.Menu{}, telegram.Denied
	}
	report := g.Limits(ctx)
	if ctx.Err() != nil || !g.policy().Allows(scope, true) || !g.admit(scope) || !g.AudienceOK(ctx, scope) {
		return telegram.Menu{}, telegram.Denied
	}
	return renderQuota(report, time.Now(), seq, resets), nil
}

var seoul = time.FixedZone("KST", 9*60*60)

func quotaValue(w backend.QuotaWindow, now time.Time, resets bool) string {
	if !w.Valid(now) {
		return "⚪ 미확인"
	}
	if resets {
		if w.Reset.IsZero() {
			return "미제공"
		}
		when := w.Reset.In(seoul)
		if when.Format("2006-01-02") == now.In(seoul).Format("2006-01-02") {
			return when.Format("15:04")
		}
		return when.Format("01/02 15:04")
	}
	dot := "🟢"
	if w.Remaining <= 10 {
		dot = "🔴"
	} else if w.Remaining <= 30 {
		dot = "🟠"
	}
	n := strings.TrimSuffix(fmt.Sprintf("%.1f", w.Remaining), ".0")
	if w.Remaining > 0 && n == "0" {
		n = "<0.1"
	}
	if w.Remaining < 100 && n == "100" {
		n = ">99.9"
	}
	return dot + " **" + n + "%**"
}

func renderQuota(report backend.QuotaReport, now time.Time, seq int64, resets bool) telegram.Menu {
	var out strings.Builder
	title, toggle, action, other := "🔋 남은 한도", "🕒 초기화 시각", "quota", "resets"
	if resets {
		title, toggle, action, other = "🕒 초기화 시각", "🔋 남은 한도", "resets", "quota"
	}
	fmt.Fprintf(&out, "**%s**  ·  %s KST", title, now.In(seoul).Format("15:04:05"))
	row := func(name string, q backend.QuotaWindows) {
		fmt.Fprintf(&out, "\n\n**%s**", name)
		if q.Notice != "" {
			fmt.Fprintf(&out, "  ·  %s", q.Notice)
		}
		if !q.Observed.IsZero() && now.Sub(q.Observed) >= time.Minute {
			fmt.Fprintf(&out, "  ·  %s 조회", q.Observed.In(seoul).Format("15:04"))
		}
		fmt.Fprintf(&out, "\n5시간 %s    주간 %s", quotaValue(q.FiveHour, now, resets), quotaValue(q.Week, now, resets))
		if resets {
			return
		}
		var first backend.QuotaWindow
		for _, w := range []backend.QuotaWindow{q.FiveHour, q.Week} {
			if w.Valid(now) && w.Remaining == 0 && !w.Reset.IsZero() && (first.Reset.IsZero() || first.Reset.Before(w.Reset)) {
				first = w
			}
		}
		if !first.Reset.IsZero() {
			fmt.Fprintf(&out, "\n↳ %s 초기화", quotaValue(first, now, true))
		}
	}
	row("Claude 1", report.Claude[0])
	row("Claude 2", report.Claude[1])
	row("Codex", report.Codex)
	row("agy · Gemini", report.Gemini)
	row("agy · Claude / GPT", report.Partner)
	out.WriteString("\n\nAnthropic API · 별도 과금 · 잔액 미제공")
	prefix := PickerPrefix + strconv.FormatInt(seq, 10) + ":"
	return telegram.Menu{Text: out.String(), Keys: telegram.Keyboard{{
		{Text: "🔄 새로고침", Data: prefix + action}, {Text: toggle, Data: prefix + other},
	}}}
}
