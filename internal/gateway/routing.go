package gateway

import (
	"fmt"
	"rolex/internal/backend/claude"
	"rolex/internal/backend/codex"
	"rolex/internal/telegram"
	"slices"
	"strings"
)

// EnableRouting is called before starting workers, independent of Telegram input.
func (g *Engine) EnableRouting(cfg codex.Config) error {
	if !g.yolo || g.harness == nil || g.routing {
		return telegram.Denied
	}
	if e := g.db.SeedHandoff(); e != nil {
		return e
	}
	g.codex = cfg
	g.routing = true
	return nil
}
func (g *Engine) AttachAnthropic(api claude.API, usage func() string) {
	g.api = api
	g.usageSummary = usage
}
func (g *Engine) routeReply(in *telegram.Input) error {
	active, m, e := g.db.Route(in.Scope, "")
	if e != nil {
		return e
	}
	if active == "" {
		active, m = "claude", g.Model()
	}
	arg := strings.ToLower(strings.TrimSpace(in.Text))
	label := "ROLEX · " + active + " · " + m
	if active == "codex" && !slices.Contains(g.codex.Models, m) {
		label += " (사용 불가 · /backend claude 로 전환 가능)"
	}
	if active == claude.APIName {
		label += " · 별도 과금"
		if !slices.Contains(g.api.Models, m) {
			label += " (API 연결 확인 필요)"
		}
	}
	if in.Command == "/status" {
		in.Reply = label + " · Telegram 직접 수신"
		if g.usageSummary != nil && g.history != nil && in.Scope.Sender == g.history.reader.Owner.Sender && in.Scope.Profile == "main" {
			in.Reply += "\n" + g.usageSummary()
		}
		if g.yolo {
			total, focused := g.db.PlanCounts(in.Scope, active, m)
			in.Reply += fmt.Sprintf("\n최근 30일 최적화 비교 %d건 · 집중 방식 %d건", total, focused)
		}
		return nil
	}
	if arg == "" {
		in.Reply = label + "\n이 대화에서 /backend claude 또는 /backend codex\n/model sonnet · opus · haiku · fable · claude-…"
		if len(g.codex.Models) > 0 {
			in.Reply += "\n/model " + strings.Join(g.codex.Models, " · ")
		} else {
			in.Reply += "\nCodex 계정을 확인할 수 없습니다."
		}
		if len(g.api.Models) > 0 {
			in.Reply += "\n/backend anthropic-api · /model api:모델명 (별도 과금)"
		}
		in.Reply += "\n실행기별 대화를 이어가며 기존 작업은 유지됩니다."
		return nil
	}
	if arg == "anthropic" || arg == "api" {
		arg = claude.APIName
	}
	if arg == claude.APIName || strings.HasPrefix(arg, "api:") && in.Command == "/model" {
		_, selected, err := g.db.Route(in.Scope, claude.APIName)
		if err != nil {
			return err
		}
		if strings.HasPrefix(arg, "api:") {
			selected = strings.TrimPrefix(arg, "api:")
		} else if selected == "" {
			selected = claude.APIDefault
		}
		if !slices.Contains(g.api.Models, selected) {
			in.Reply = "Anthropic API 연결 또는 모델을 확인해 주세요. 기존 설정을 유지합니다."
			return nil
		}
		in.Backend, in.Model = claude.APIName, selected
	} else if arg == "claude" || arg == "codex" {
		_, in.Model, e = g.db.Route(in.Scope, arg)
		if e != nil {
			return e
		}
		in.Backend = arg
		if in.Model == "" && arg == "claude" {
			in.Model = g.Model()
		}
		if arg == "codex" && !slices.Contains(g.codex.Models, in.Model) {
			in.Model = g.codex.Default
		}
	} else if in.Command == "/model" && ValidModel(arg) {
		in.Backend, in.Model = "claude", arg
	} else if in.Command == "/model" && slices.Contains(g.codex.Models, arg) {
		in.Backend, in.Model = "codex", arg
	} else {
		in.Reply = "지원하는 실행기와 모델은 /model 에서 확인해 주세요."
		return nil
	}
	if in.Model == "" {
		in.Backend = ""
		in.Reply = "Codex 로그인을 확인할 수 없어 기존 설정을 유지합니다."
		return nil
	}
	if active == in.Backend && m == in.Model {
		in.Backend, in.Model = "", ""
		in.Reply = label + " 사용 중입니다."
		return nil
	}
	in.Reply = "이 대화의 다음 요청부터 " + in.Backend + " · " + in.Model + "을 사용합니다. 진행 중인 작업은 그대로 이어집니다."
	if in.Backend == claude.APIName {
		in.Reply += "\nAnthropic API 사용량은 구독과 별도 과금됩니다."
	}
	return nil
}
