package gateway

import (
	"context"
	"crypto/sha256"
	"fmt"
	"rolex/internal/backend/agy"
	"rolex/internal/backend/claude"
	"rolex/internal/telegram"
	"slices"
	"strconv"
	"strings"
)

const PickerPrefix = "rx:"
const pageSize = 8

// One Gemini button per family. Keep the CLI ID on the persisted route
// so jobs and resumes use the exact effort selected when they started.
func menuModel(engine, id string) string {
	if engine == "claude" && ValidModel(id) && !strings.HasPrefix(id, "claude-") {
		return id + " (최신)"
	}
	if engine == agy.Name && strings.HasPrefix(id, "gemini-") {
		base, _ := agy.SplitEffort(id)
		return base
	}
	return id
}

func agyChoices(ids []string) []string {
	var choices []string
	for _, id := range ids {
		base := menuModel(agy.Name, id)
		if !slices.Contains(choices, base) {
			choices = append(choices, base)
		}
	}
	return choices
}

func agyLabel(id string) string {
	switch id {
	case "gemini-helium":
		return "Gemini Helium"
	case "gemini-4-hydrogen":
		return "Gemini Hydrogen"
	case "gemini-4-carbon":
		return "Gemini Carbon"
	case "gemini-4-neon":
		return "Gemini Neon"
	case "gemini-pro-orchestrator":
		return "Orchestrator (Carbon)"
	case "gemini-pro-orchestrator-neon":
		return "Orchestrator (Neon)"
	}
	return id
}

func modelToken(m string) string { return fmt.Sprintf("m:%x", sha256.Sum256([]byte(m)))[:18] }

// Recheck the recipient after asynchronous model discovery.
func (g *Engine) ModelMenu(ctx context.Context, s telegram.Scope, cmd string, seq int64) (telegram.Menu, error) {
	if ctx.Err() != nil || !g.routing || !g.policy().Allows(s, true) || g.admit == nil || !g.admit(s) || !g.AudienceOK(ctx, s) {
		return telegram.Menu{}, telegram.Denied
	}
	return g.Picker(s, cmd, seq, "home")
}

func (g *Engine) Picker(s telegram.Scope, cmd string, seq int64, action string) (telegram.Menu, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.picker(s, cmd, seq, action)
}

func (g *Engine) picker(s telegram.Scope, cmd string, seq int64, action string) (telegram.Menu, error) {
	var out telegram.Menu
	engine, model, effort, e := g.selection(s, false)
	if e != nil {
		return out, e
	}
	if engine == "" {
		engine = "claude"
		model = g.Model()
	}
	prefix := ""
	if cmd == "/model" && strings.HasPrefix(action, "d:") {
		cmd = "/default"
		prefix = "d:"
		action = strings.TrimPrefix(action, "d:")
	}
	button := func(text, act string) telegram.Button {
		if act != "x" {
			act = prefix + act
		}
		return telegram.Button{Text: text, Data: fmt.Sprintf("%s%d:%s", PickerPrefix, seq, act)}
	}
	mark := func(label string, selected bool) string {
		if selected {
			return "✓ " + label
		}
		return label
	}
	cancel := button("닫기", "x")
	out.Text = "현재 " + engine + " · " + menuModel(engine, model) + " · 추론 " + levelName(effort)
	if cmd == "/reasoning" {
		if action != "home" {
			return telegram.Menu{}, telegram.Denied
		}
		levels := g.levels(engine, model)
		out.Text += "\n다음 요청의 추론 강도를 고르세요."
		if len(levels) == 0 {
			out.Text += "\n이 모델은 자동 설정만 가능합니다."
		}
		for i, v := range levels {
			if i%3 == 0 {
				out.Keys = append(out.Keys, nil)
			}
			j := len(out.Keys) - 1
			out.Keys[j] = append(out.Keys[j], button(mark(v, v == effort), "r:"+v))
		}
		out.Keys = append(out.Keys, []telegram.Button{button("기본 강도 복원", "r:auto"), cancel})
		return out, nil
	}
	if cmd == "/default" || cmd == "/model" {
		b, m, f, err := g.selection(s, true)
		if err != nil {
			return out, err
		}
		out.Text += "\n내 기본값 " + b + " · " + menuModel(b, m) + " · 추론 " + levelName(f)
		if cmd == "/default" {
			out.Text += "\n내 기본값 변경 · 현재 대화와 모델을 따로 고르지 않은 내 대화에 적용됩니다."
		}
	}
	if action == "home" {
		if g.previous != "" {
			out.Text += "\n갱신 실패로 이전 목록 표시 · " + g.previous
		}
		a, b := "claude:0", "codex:0"
		if cmd == "/backend" {
			a, b = "b:claude", "b:codex"
			out.Text += "\n이 대화에서 사용할 실행기를 선택하세요."
		} else {
			out.Text += "\n실행기를 고르면 모델 목록이 열립니다."
		}
		row := []telegram.Button{button(mark("Claude", engine == "claude"), a)}
		if len(g.codex.Models) > 0 {
			row = append(row, button(mark("Codex", engine == "codex"), b))
		} else {
			out.Text += "\nCodex 로그인 확인이 필요합니다."
		}
		if len(g.agy.Models) > 0 {
			next := "agy:0"
			if cmd == "/backend" {
				next = "b:agy"
			}
			row = append(row, button(mark("Antigravity", engine == agy.Name), next))
		}
		out.Keys = telegram.Keyboard{row}
		if len(g.api.Models) > 0 {
			next := "api:0"
			if cmd == "/backend" {
				next = "b:" + claude.APIName
			}
			out.Keys = append(out.Keys, []telegram.Button{button(mark("Anthropic API · 별도 과금", engine == claude.APIName), next)})
		} else if g.Limits != nil {
			out.Text += "\nAnthropic API 연결을 확인할 수 없습니다."
		}
		out.Keys = append(out.Keys, []telegram.Button{cancel})
		if cmd == "/model" {
			out.Keys = append(out.Keys, []telegram.Button{button("내 기본값 변경", "d:home"), button("기본값 따르기", "inherit")})
		}
		if cmd == "/default" {
			out.Keys = append(out.Keys, []telegram.Button{button("현재 모델과 추론 강도 저장", "current")})
		}
		return out, nil
	}
	family, num, ok := strings.Cut(action, ":")
	page, err := strconv.Atoi(num)
	models := g.claudeChoices()
	if family == "codex" {
		models = g.codex.Models
	} else if family == "api" {
		models = g.api.Models
	} else if family == agy.Name {
		models = agyChoices(g.agy.Models)
	}
	if (cmd == "/model" || cmd == "/default") && action == "claude:0" && len(models) == 0 {
		out.Text += "\nClaude 구독 목록을 확인할 수 없습니다. 기존 설정은 유지됩니다."
		out.Keys = telegram.Keyboard{{button("‹ 뒤로", "home"), cancel}}
		return out, nil
	}
	if (cmd != "/model" && cmd != "/default") || !ok || err != nil || family != "claude" && family != "codex" && family != "api" && family != agy.Name || page < 0 || page >= (len(models)+pageSize-1)/pageSize {
		return telegram.Menu{}, telegram.Denied
	}
	if cmd == "/default" {
		out.Text += "\n기본 " + family + " 모델을 고르세요."
	} else {
		out.Text += "\n" + family + " 모델을 선택하세요. 이 대화에만 적용됩니다."
	}
	if family == "claude" {
		out.Text += "\n‘최신’은 새 버전을 따라갑니다. 버전 번호를 고르면 고정됩니다."
	}
	if family == agy.Name {
		out.Text += "\nGemini 추론 강도는 /reasoning 에서 변경합니다."
	}
	if family == "api" {
		out.Text += "\nAnthropic API · 구독과 별도 과금"
	}
	for i := page * pageSize; i < min(len(models), (page+1)*pageSize); i++ {
		if i%2 == 0 {
			out.Keys = append(out.Keys, nil)
		}
		j := len(out.Keys) - 1
		name := models[i]
		label := name
		if family == "claude" {
			label = claudeLabel(name)
			if !strings.HasPrefix(name, "claude-") {
				label = claudeLabel(name) + " 최신"
			}
		}
		token := name
		selected := name == model && engine == family
		if family == "api" {
			token = "api:" + name
			label = claudeLabel(name)
			selected = name == model && engine == claude.APIName
		}
		if family == agy.Name {
			token = "agy:" + name
			label = agyLabel(name)
			selected = engine == agy.Name && name == menuModel(engine, model)
		}
		out.Keys[j] = append(out.Keys[j], button(mark(label, selected), modelToken(token)))
	}
	if len(models) > pageSize {
		nav := []telegram.Button{}
		if page > 0 {
			nav = append(nav, button("◀ 이전", family+":"+strconv.Itoa(page-1)))
		}
		if (page+1)*pageSize < len(models) {
			nav = append(nav, button("다음 ▶", family+":"+strconv.Itoa(page+1)))
		}
		out.Keys = append(out.Keys, nav)
		out.Text += fmt.Sprintf(" (%d/%d)", page+1, (len(models)+pageSize-1)/pageSize)
	}
	out.Keys = append(out.Keys, []telegram.Button{button("‹ 뒤로", "home"), cancel})
	return out, nil
}

// Click verifies Telegram's authenticated sender independently of the author
// of the bot message. Data can select a known model, never arbitrary input.
func (g *Engine) Click(ctx context.Context, uid int64, q *telegram.Callback) (telegram.Scope, telegram.Menu, error) {
	var empty telegram.Scope
	var none telegram.Menu
	if !g.routing || q == nil || q.ID == "" || q.From.Bot || q.Message == nil || !strings.HasPrefix(q.Data, PickerPrefix) || len(q.Data) > 64 {
		return empty, none, telegram.Denied
	}
	n, action, ok := strings.Cut(strings.TrimPrefix(q.Data, PickerPrefix), ":")
	seq, e := strconv.ParseInt(n, 10, 64)
	m := q.Message
	p := g.policy()
	if !ok || e != nil || seq <= 0 || !m.From.Bot || m.From.ID != p.BotID || m.ID <= 0 || len(m.ForwardOrigin) != 0 || m.SenderChat != nil || m.Business != "" {
		return empty, none, telegram.Denied
	}
	probe := telegram.Message{From: q.From, Chat: m.Chat, Topic: m.Topic, Thread: m.Thread, ID: m.ID, Date: m.Date, Text: "/model"}
	in, e := p.Admit(telegram.Update{ID: uid, Message: &probe})
	if e != nil || !p.Allows(in.Scope, true) || g.admit == nil || !g.admit(in.Scope) || !g.AudienceOK(ctx, in.Scope) {
		return empty, none, telegram.Denied
	}
	if action == "quota" || action == "resets" {
		if !g.canReadLimits(in.Scope) || !g.db.QuotaMenu(in.Scope, seq, m.ID) {
			return empty, none, telegram.Denied
		}
		return in.Scope, telegram.Menu{QuotaSeq: seq, ResetTimes: action == "resets"}, nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.policy().Allows(in.Scope, true) {
		return empty, none, telegram.Denied
	}
	cmd, e := g.db.MenuCommand(in.Scope, seq, m.ID)
	if e != nil {
		return empty, none, e
	}
	in.Command = cmd
	switch {
	case action == "x":
		in.Text = "cancel"
		in.Reply = "선택을 닫았습니다. 설정은 그대로입니다."
	case cmd == "/reasoning" && strings.HasPrefix(action, "r:"):
		in.Text = strings.TrimPrefix(action, "r:")
		if in.Text == "" {
			return empty, none, telegram.Denied
		}
	case cmd == "/model" && action == "inherit":
		in.Text = "default"
	case cmd == "/default" && action == "current" || cmd == "/model" && action == "d:current":
		in.Command = "/default"
		in.Text = "current"
	case cmd == "/backend" && (action == "b:claude" || action == "b:codex" || action == "b:"+claude.APIName && len(g.api.Models) > 0 || action == "b:agy" && len(g.agy.Models) > 0):
		in.Text = strings.TrimPrefix(action, "b:")
	case (cmd == "/default" || cmd == "/model") && strings.HasPrefix(action, "m:") || cmd == "/model" && strings.HasPrefix(action, "d:m:"):
		if strings.HasPrefix(action, "d:") {
			in.Command = "/default"
			action = strings.TrimPrefix(action, "d:")
		}
		for _, choices := range [][]string{g.claudeChoices(), g.codex.Models} {
			for _, v := range choices {
				if modelToken(v) == action {
					in.Text = v
				}
			}
		}
		for _, v := range g.api.Models {
			if modelToken("api:"+v) == action {
				in.Text = "api:" + v
			}
		}
		for _, v := range agyChoices(g.agy.Models) {
			if modelToken("agy:"+v) == action {
				in.Text = "agy:" + v
			}
		}
		if in.Text == "" {
			return empty, none, telegram.Denied
		}
	default:
		menu, err := g.picker(in.Scope, cmd, seq, action)
		return in.Scope, menu, err
	}
	if action != "x" {
		if e = g.routeReply(&in); e != nil {
			return empty, none, e
		}
	}
	in.FromPicker = true
	a, e := g.db.Accept(in)
	if e != nil {
		return empty, none, e
	}
	if a.Duplicate {
		return empty, none, telegram.Denied
	}
	return in.Scope, telegram.Menu{Text: in.Reply}, nil
}
