package gateway

import (
	"fmt"
	"regexp"
	"rolex/internal/backend/agy"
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

// EnableAgy exposes the Antigravity CLI as one more backend. An empty config
// (CLI missing, not signed in, or suspended) leaves it hidden.
func (g *Engine) EnableAgy(cfg agy.Config) error {
	if !g.routing {
		return telegram.Denied
	}
	g.agy = cfg
	return nil
}
func (g *Engine) AttachAnthropic(api claude.API, usage func() string) {
	g.api = api
	g.usageSummary = usage
}

var modernClaude = regexp.MustCompile(`^(?:sonnet|haiku|opus|fable|claude-(?:fable-5|(?:opus|sonnet|haiku)-5|opus-4-[78])(?:-.*)?)$`)

func (g *Engine) levels(engine, m string) []string {
	if engine == agy.Name {
		base, level := agy.SplitEffort(m)
		if level == "" {
			return nil
		}
		var levels []string
		for _, candidate := range []string{"none", "low", "medium", "high", "xhigh", "max"} {
			if slices.Contains(g.agy.Models, base+"-"+candidate) {
				levels = append(levels, candidate)
			}
		}
		return levels
	}
	if engine == "codex" {
		return g.codex.Efforts[m]
	}
	if modernClaude.MatchString(m) {
		return []string{"low", "medium", "high", "xhigh", "max"}
	}
	if strings.HasPrefix(m, "claude-opus-4-6") {
		return []string{"low", "medium", "high", "max"}
	}
	if strings.HasPrefix(m, "claude-sonnet-4-6") || strings.HasPrefix(m, "claude-opus-4-5") {
		return []string{"low", "medium", "high"}
	}
	return nil
}
func levelName(level string) string {
	if level == "" {
		return "자동"
	}
	return level
}
func (g *Engine) effectiveEffort(engine, model, selected string) string {
	if engine == agy.Name {
		_, level := agy.SplitEffort(model)
		return level
	}
	levels := g.levels(engine, model)
	if selected != "" && slices.Contains(levels, selected) {
		return selected
	}
	if slices.Contains(levels, "high") {
		return "high"
	}
	return ""
}
func (g *Engine) selection(s telegram.Scope, def bool) (engine, model, effort string, err error) {
	v, e := g.db.Selection(s, def)
	if v.Backend == "" {
		return "claude", g.Model(), g.effectiveEffort("claude", g.Model(), ""), e
	}
	return v.Backend, v.Model, g.effectiveEffort(v.Backend, v.Model, v.Effort), e
}
func (g *Engine) agySelection(id, active, current string) string {
	if !strings.HasPrefix(id, "gemini-") || !slices.Contains(agyChoices(g.agy.Models), id) {
		return id
	}
	if active == agy.Name && menuModel(active, current) == id && slices.Contains(g.agy.Models, current) {
		return current
	}
	for _, level := range []string{"high", "medium", "low", "xhigh", "max", "none"} {
		if slices.Contains(g.agy.Models, id+"-"+level) {
			return id + "-" + level
		}
	}
	return id
}

func (g *Engine) routeReply(in *telegram.Input) error {
	active, m, effort, e := g.selection(in.Scope, false)
	if e != nil {
		return e
	}
	if active == "" {
		active, m = "claude", g.Model()
	}
	arg := strings.ToLower(strings.TrimSpace(in.Text))
	label := "ROLEX · " + active + " · " + menuModel(active, m) + " · 추론 " + levelName(effort)
	if in.Command == "/reasoning" {
		levels := g.levels(active, m)
		if arg == "" {
			in.Reply = label
			return nil
		}
		if arg != "auto" && !slices.Contains(levels, arg) {
			in.Reply = "이 모델에서 선택할 수 없습니다. /reasoning 으로 확인하세요."
			return nil
		}
		if arg == "auto" {
			arg = g.effectiveEffort(active, m, "")
			if active == agy.Name && slices.Contains(levels, "high") {
				arg = "high"
			}
		}
		if active == agy.Name && arg != "" {
			base, _ := agy.SplitEffort(m)
			m = base + "-" + arg
			if !slices.Contains(g.agy.Models, m) {
				return telegram.Denied
			}
		}
		in.Backend, in.Model, in.Effort = active, m, arg
		in.Reply = active + " · " + menuModel(active, m) + " · 추론 " + levelName(arg) + " 설정을 다음 요청부터 적용합니다."
		return nil
	}
	if in.Command == "/model" && arg == "default" {
		b, mod, ef, err := g.selection(in.Scope, true)
		if err != nil {
			return err
		}
		in.Backend, in.Model, in.Effort, in.Inherit = b, mod, ef, true
		in.Reply = "내 기본 설정을 따릅니다. " + b + " · " + menuModel(b, mod) + " · 추론 " + levelName(ef)
		return nil
	}
	save := in.Command == "/default"
	if active == "codex" && !slices.Contains(g.codex.Models, m) {
		label += " (사용 불가 · /backend claude 로 전환 가능)"
	}
	if active == agy.Name && !slices.Contains(g.agy.Models, m) {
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
		private := g.history != nil && in.Scope.Profile == "main" && in.Scope.Bot == g.history.reader.Owner.Bot &&
			in.Scope.Sender == g.history.reader.Owner.Sender && (in.Scope == g.history.reader.Owner ||
			in.Scope.Kind == "topic" && in.Scope.Access == "forum-owner")
		if g.usageSummary != nil && private {
			in.Reply += "\n" + g.usageSummary()
			if counts, last, err := g.db.SubscriptionCounts(in.Scope, [2]string{claude.First, claude.Second}); err == nil && last != "" {
				slot := 1
				if last == claude.Second {
					slot = 2
				}
				in.Reply += fmt.Sprintf("\n이 대화 구독 최근 %d건 · 1번 %d건 · 2번 %d건 · 직전 %d번", counts[0]+counts[1], counts[0], counts[1], slot)
			}
		}
		if g.yolo {
			total, focused := g.db.PlanCounts(in.Scope, active, m)
			in.Reply += fmt.Sprintf("\n최근 30일 최적화 비교 %d건 · 집중 방식 %d건", total, focused)
		}
		in.Reply += g.tokenStatus(in.Scope, private)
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
		if len(g.agy.Models) > 0 {
			in.Reply += "\n/backend agy · /model agy:모델명 (Antigravity)"
		}
		in.Reply += "\n실행기별 대화를 이어가며 기존 작업은 유지됩니다."
		return nil
	}
	if arg == "anthropic" || arg == "api" {
		arg = claude.APIName
	}
	if save && arg == "current" {
		in.Backend, in.Model, in.Effort = active, m, effort
	} else if arg == claude.APIName || strings.HasPrefix(arg, "api:") && (save || in.Command == "/model") {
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
	} else if arg == agy.Name || (strings.HasPrefix(arg, "agy:") || strings.HasPrefix(arg, "gemini-")) && (save || in.Command == "/model") {
		_, selected, err := g.db.Route(in.Scope, agy.Name)
		if err != nil {
			return err
		}
		if arg != agy.Name {
			selected = g.agySelection(strings.TrimPrefix(arg, "agy:"), active, m)
		} else if selected == "" {
			selected = g.agySelection(menuModel(agy.Name, g.agy.Default), active, m)
		}
		if !slices.Contains(g.agy.Models, selected) {
			in.Reply = "Antigravity 연결 또는 모델을 확인해 주세요. 기존 설정을 유지합니다."
			return nil
		}
		in.Backend, in.Model = agy.Name, selected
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
	} else if (save || in.Command == "/model") && ValidModel(arg) {
		in.Backend, in.Model = "claude", pinnedClaude(arg)
	} else if (save || in.Command == "/model") && slices.Contains(g.codex.Models, arg) {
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
	in.Effort = g.effectiveEffort(in.Backend, in.Model, in.Effort)
	if save {
		in.SaveDefault = true
		if active == in.Backend && m == in.Model {
			in.Effort = effort
		}
		in.Reply = "내 기본 설정으로 저장했습니다. " + in.Backend + " · " + menuModel(in.Backend, in.Model) + " · 추론 " + levelName(in.Effort) + "\n이 대화와 별도 선택이 없는 내 대화에 적용됩니다."
		if in.Backend == claude.APIName {
			in.Reply += "\nAnthropic API 별도 과금"
		}
		return nil
	}
	if active == in.Backend && m == in.Model {
		in.Backend, in.Model = "", ""
		in.Reply = label + " 사용 중입니다."
		return nil
	}
	in.Reply = "이 대화의 다음 요청부터 " + in.Backend + " · " + menuModel(in.Backend, in.Model) + " · 추론 " + levelName(in.Effort) + "을 사용합니다. 진행 중인 작업은 그대로 이어집니다."
	if in.Backend == claude.APIName {
		in.Reply += "\nAnthropic API 사용량은 구독과 별도 과금됩니다."
	}
	return nil
}
