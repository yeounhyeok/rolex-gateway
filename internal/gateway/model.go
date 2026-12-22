package gateway

import (
	"regexp"
	"rolex/internal/backend/agy"
	"rolex/internal/backend/claude"
	"rolex/internal/telegram"
	"strings"
)

var modelName = regexp.MustCompile(`^(sonnet|opus|haiku|fable|claude-[a-z0-9][a-z0-9.\-]{2,40})$`)
var claudeVersion = regexp.MustCompile(`^claude-([a-z][a-z0-9]*)-([0-9]{1,2})(?:-([0-9]{1,2}))?(-[0-9]{8})?$`)
var agyModel = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{2,80}$`)
var gptModel = regexp.MustCompile(`^gpt-[A-Za-z0-9.-]{1,60}$`)

func claudeLabel(id string) string {
	if m := claudeVersion.FindStringSubmatch(id); m != nil {
		version := m[2]
		if m[3] != "" {
			version += "." + m[3]
		}
		return strings.ToUpper(m[1][:1]) + m[1][1:] + " " + version + m[4]
	}
	if !strings.HasPrefix(id, "claude-") && ValidModel(id) {
		return strings.ToUpper(id[:1]) + id[1:]
	}
	return id
}

// Derive a complete label from an ASCII model ID when the provider
// supplies no display name. Never use these labels as route or callback IDs.
func modelWords(id, sep string) string {
	parts := strings.Split(id, "-")
	for i, part := range parts {
		if len(part) > 0 && part[0] >= 'a' && part[0] <= 'z' {
			parts[i] = strings.ToUpper(part[:1]) + part[1:]
		}
	}
	return strings.Join(parts, sep)
}

func (c modelCatalog) modelLabel(engine, id string) string {
	switch engine {
	case "claude", claude.APIName:
		return claudeLabel(c.resolveModel(engine, id))
	case "codex":
		if name := c.codex.DisplayNames[id]; name != "" {
			return name
		}
		if gptModel.MatchString(id) {
			return "GPT-" + modelWords(strings.TrimPrefix(id, "gpt-"), "-")
		}
	case agy.Name:
		base, _ := agy.SplitEffort(id)
		switch {
		case base == "gemini-pro-orchestrator":
			return "Gemini Pro Orchestrator (Carbon)"
		case strings.HasPrefix(base, "gemini-"):
			return modelWords(base, " ")
		case strings.HasPrefix(base, "claude-"):
			return claudeLabel(base)
		case gptModel.MatchString(base):
			return c.modelLabel("codex", base)
		}
		return base
	}
	return id
}

func (c modelCatalog) answerModelLabel(engine, actual, selected string) string {
	format := func(id string) string {
		switch {
		case engine == claude.APIName && ValidModel(id):
			return "Anthropic API · " + c.modelLabel(engine, id)
		case engine == "claude" && ValidModel(id):
			return "Claude " + strings.TrimPrefix(c.modelLabel(engine, id), "claude-")
		case engine == agy.Name && agyModel.MatchString(id):
			return "Antigravity · " + c.modelLabel(engine, id)
		case engine == "codex" && gptModel.MatchString(id):
			return "Codex · " + c.modelLabel(engine, id)
		}
		return ""
	}
	if label := format(actual); label != "" {
		return label
	}
	if label := format(selected); label != "" {
		return "설정 모델 · " + label
	}
	return ""
}

// ValidModel accepts the CLI aliases and explicit claude-* ids.
func ValidModel(s string) bool { return modelName.MatchString(s) }

// Model is the model new native processes start with.
func (g *Engine) Model() string {
	g.mmu.Lock()
	defer g.mmu.Unlock()
	return g.model
}

// SetModelHook receives every accepted change so the caller can persist it.
func (g *Engine) SetModelHook(initial string, save func(string)) {
	g.mmu.Lock()
	defer g.mmu.Unlock()
	if ValidModel(initial) {
		g.model = initial
	}
	g.saveModel = save
}

// modelReply handles /model with g.mu held: show, or switch (idle processes restart with --resume).
func (g *Engine) modelReply(in *telegram.Input) {
	arg := strings.ToLower(strings.TrimSpace(in.Text))
	changed := false
	g.mmu.Lock()
	defer func() {
		g.mmu.Unlock()
		if changed {
			g.pool.DiscardIdle()
		}
	}()
	switch {
	case arg == "":
		in.Reply = "현재 모델: " + g.model + "\n변경: /model sonnet · opus · haiku (또는 claude-… 전체 이름)\n다음 메시지부터 적용되며 대화는 이어집니다."
	case !ValidModel(arg):
		in.Reply = "알 수 없는 모델 이름입니다. sonnet · opus · haiku 또는 claude-… 형식만 받습니다."
	case arg == g.model:
		in.Reply = "이미 " + arg + " 입니다."
	default:
		g.model = arg
		if g.saveModel != nil {
			g.saveModel(arg)
		}
		changed = true
		in.Reply = "모델을 " + arg + " 로 바꿨습니다. 다음 메시지부터 적용되며 대화는 이어집니다. (실행 중인 답변은 이전 모델로 끝납니다.)"
	}
}
