package gateway

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"rolex/internal/continuity"
	"rolex/internal/legacy"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strconv"
	"strings"
	"time"
)

// Queries live only in this worker. No history payload, query, native binding
// or conversation turn is written to the gateway database.
type lookupTicket struct {
	scope   telegram.Scope
	phrase  string
	expires time.Time
	source  int64
}
type privateHistory struct {
	reader  legacy.Reader
	pending map[int64]lookupTicket
}

// AttachHistory is opt-in, before serving. Neither a manifest nor a group
// admin role can select the owner or a fallback destination.
func (g *Engine) AttachHistory(owner telegram.Scope, home, manifest string) error {
	p := g.policy()
	if g.history != nil || owner.Kind != "dm" || owner.Profile != "main" || !p.Allows(owner, true) || !filepath.IsAbs(home) || !filepath.IsAbs(manifest) {
		return telegram.Denied
	}
	r := legacy.Reader{Home: home, Manifest: manifest, Owner: owner, Policy: func() telegram.Policy {
		current := g.policy()
		if current.BotID != p.BotID || !current.Allows(owner, true) || (g.admit != nil && !g.admit(owner)) {
			return telegram.Policy{}
		}
		return current
	}}
	g.history = &privateHistory{r, make(map[int64]lookupTicket)}
	return nil
}
func (g *Engine) historyAllows(s telegram.Scope) bool {
	h := g.history
	return h != nil && (s == h.reader.Owner || g.RecallPath != "" && g.yolo && s.Kind == "topic" && g.harness != nil && g.harness.guards[s.Chat] != nil) && h.reader.Policy().Allows(s, true) && (g.admit == nil || g.admit(s))
}

// g.mu is held by ingest.
func (g *Engine) queueHistory(in telegram.Input) (store.Action, error) {
	if !g.historyAllows(in.Scope) || !legacy.ValidPhrase(in.Text) {
		return store.Action{}, telegram.Denied
	}
	pending := g.history.pending
	now := time.Now()
	for seq, t := range pending {
		if !now.Before(t.expires) {
			delete(pending, seq)
		}
	}
	if len(pending) >= 8 {
		return store.Action{}, telegram.Denied
	}
	ticket := lookupTicket{in.Scope, in.Text, now.Add(time.Minute), in.MessageID}
	in.Text = ""
	a, err := g.db.Accept(in)
	if err == nil && !a.Duplicate {
		pending[a.Seq] = ticket
	}
	return a, err
}
func (g *Engine) renderHistory(ctx context.Context, d *store.Delivery) bool {
	h := g.history
	if h == nil {
		return false
	}
	g.mu.Lock()
	t, ok := h.pending[d.Seq]
	g.mu.Unlock()
	defer func() { g.mu.Lock(); delete(h.pending, d.Seq); g.mu.Unlock() }()
	if !ok || !time.Now().Before(t.expires) || d.Job != 0 || d.ProgressID != 0 || t.scope != d.Scope || t.source != d.Source || !g.historyAllows(d.Scope) {
		return false
	}
	sub, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if g.RecallPath != "" {
		body, err := g.archive(sub, d.Seq, []string{t.phrase}, false)
		if err != nil {
			d.Body = "과거 대화 검색에 실패했습니다."
		} else if body == "" {
			d.Body = "이 대화에서 일치하는 과거 기록을 찾지 못했습니다."
		} else {
			d.Body = "같은 대화의 발췌 · 참고용\n" + body
		}
		g.mu.Lock()
		_, ok = h.pending[d.Seq]
		g.mu.Unlock()
		return ok && ctx.Err() == nil && time.Now().Before(t.expires) && g.historyAllows(d.Scope) && g.AudienceOK(ctx, d.Scope)
	}
	hits, e := h.reader.Lookup(sub, d.Scope, t.phrase)
	if ctx.Err() != nil || !g.historyAllows(d.Scope) {
		return false
	}
	switch {
	case e != nil:
		d.Body = "기존 DM 기록을 확인할 수 없습니다."
	case len(hits) == 0:
		d.Body = "현재 연결된 DM 세션의 최근 64개 기록에서 표시할 결과가 없습니다."
	default:
		var b strings.Builder
		b.WriteString("이전 DM 발췌 · 참고용")
		for _, x := range hits {
			if x.Role == "user" {
				b.WriteString("\n질문 │ ")
			} else {
				b.WriteString("\n답변 │ ")
			}
			b.WriteString(x.Text)
		}
		d.Body = b.String()
	}
	g.mu.Lock()
	_, ok = h.pending[d.Seq]
	g.mu.Unlock()
	return ok && time.Now().Before(t.expires) && g.historyAllows(d.Scope)
}

func (g *Engine) archive(ctx context.Context, seq int64, keys []string, auto bool) (string, error) {
	args := []string{"-I", "-B", g.RecallPath, strconv.FormatInt(seq, 10)}
	if auto {
		args = append(args, "--auto")
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/python3", args...)
	data, e := json.Marshal(keys)
	if e != nil {
		return "", e
	}
	cmd.Stdin = strings.NewReader(string(data))
	b, e := cmd.Output()
	if e != nil {
		return "", e
	}
	var lines []string
	for _, l := range strings.Split(string(b), "\n") {
		if v := continuity.Clean(l); v != "" {
			lines = append(lines, v)
		}
	}
	return strings.Join(lines, "\n"), nil
}
