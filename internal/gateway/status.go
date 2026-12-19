package gateway

import (
	"fmt"
	"strings"
	"time"

	"github.com/dustin/go-humanize"
	"rolex/internal/backend/agy"
	"rolex/internal/backend/claude"
	"rolex/internal/store"
	"rolex/internal/telegram"
)

func (g *Engine) tokenStatus(scope telegram.Scope, private bool) string {
	report, err := g.db.StatusUsage(scope, private, time.Now().Unix())
	if err != nil {
		return "\n토큰 사용량을 조회할 수 없습니다."
	}
	return formatTokenStatus(report, private)
}

func measured(n int64, missing int) string {
	if missing == 0 {
		return humanize.Comma(n)
	}
	if n == 0 {
		return "미계측"
	}
	return "≥" + humanize.Comma(n)
}

func formatTokenStatus(report store.TokenReport, private bool) string {
	var text strings.Builder
	where := "이 대화 · 내 요청"
	if private {
		where = "Telegram 전체"
	}
	fmt.Fprintf(&text, "\n\n📊 토큰 사용량 · %s\n", where)
	var total, subscription, other store.TokenUsage
	for slot, usage := range report.Slots {
		total.Add(usage)
		switch slot {
		case claude.First, claude.Second:
			subscription.Add(usage)
		case "codex", agy.Name, claude.APIName:
		default:
			other.Add(usage)
		}
	}
	line := func(name string, u store.TokenUsage) {
		fmt.Fprintf(&text, "%s · 24시간 %s · 7일 %s", name, measured(u.Day(), u.Missing), measured(u.Week, u.WeekMissing))
		if u.Count > 0 {
			fmt.Fprintf(&text, "\n  신규 %s · 캐시 %s · 출력 %s", humanize.Comma(u.Fresh), humanize.Comma(u.Cached), humanize.Comma(u.Output))
		}
	}
	line("합계", total)
	if input := total.Fresh + total.Cached; input > 0 {
		fmt.Fprintf(&text, "\n  24시간 %d건 · 입력 캐시 적중률 %.1f%%", total.Count, 100*float64(total.Cached)/float64(input))
	}
	line("\n\n• Claude 구독", subscription)
	if private {
		a, b := report.Slots[claude.First], report.Slots[claude.Second]
		fmt.Fprintf(&text, "\n  24시간 계정별 · 1번 %s · 2번 %s", measured(a.Day(), a.Missing), measured(b.Day(), b.Missing))
	}
	line("\n• Codex", report.Slots["codex"])
	line("\n• Antigravity (agy)", report.Slots[agy.Name])
	line("\n• Anthropic API", report.Slots[claude.APIName])
	if other.Week > 0 || other.WeekMissing > 0 {
		line("\n• 기타", other)
	}
	text.WriteString("\n\n전송 완료 건을 접수 시각으로 집계합니다.\n상세는 24시간 기준이며 신규 입력에 캐시 쓰기를 포함합니다.")
	if total.WeekMissing > 0 {
		fmt.Fprintf(&text, "\n미계측 제외 · 24시간 %d건 · 7일 %d건", total.Missing, total.WeekMissing)
	}
	if report.Interrupted > 0 {
		fmt.Fprintf(&text, "\n별도 · 24시간 Codex 중단 %d건 · 최소 %s토큰", report.Interrupted, humanize.Comma(report.PartialTokens))
	}
	return text.String() + "\n"
}
