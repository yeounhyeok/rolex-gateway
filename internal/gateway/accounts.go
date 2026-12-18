package gateway

import (
	"context"
	"errors"
	"rolex/internal/backend"
	"rolex/internal/backend/agy"
	"rolex/internal/backend/claude"
	"rolex/internal/backend/codex"
	"rolex/internal/continuity"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"slices"
)

// Quota reads cached percentages only, without doing I/O on a request.
type Quota func([2]claude.Identity) [2]backend.Load

func NewDual(db *store.Store, policy func() telegram.Policy, profile continuity.Profile, pair claude.Pair, model string, quota Quota) (*Engine, error) {
	return NewDualScoped(db, policy, profile, pair, model, quota, false)
}

// Only the exact owner DM can opt into checklist and restricted input reads.
func NewDualScoped(db *store.Store, policy func() telegram.Policy, profile continuity.Profile, pair claude.Pair, model string, quota Quota, ownerTools bool) (*Engine, error) {
	return newDual(db, policy, profile, pair, model, quota, func(t store.Turn, prompt string) (session.Stream, error) {
		tools := ownerTools && t.Scope == profile.Owner && policy().Allows(t.Scope, true)
		return pair.OpenScoped(context.Background(), claude.Identity{Name: t.Slot, Fingerprint: t.IdentityHash}, model, prompt, t.Native, t.Resume, tools)
	})
}

// NewDualAgent gives the exact owner a scope-specific restricted
// native tool set with streamed progress. Everything else is denied by the policy snapshot.
func NewDualAgent(db *store.Store, policy func() telegram.Policy, profile continuity.Profile, pair claude.Pair, model string, quota Quota) (*Engine, error) {
	return newAgent(db, policy, profile, pair, model, quota, false)
}
func NewOwnerAgent(db *store.Store, policy func() telegram.Policy, profile continuity.Profile, pair claude.Pair, model string, quota Quota) (*Engine, error) {
	return newAgent(db, policy, profile, pair, model, quota, true)
}
func newAgent(db *store.Store, policy func() telegram.Policy, profile continuity.Profile, pair claude.Pair, model string, quota Quota, yolo bool) (*Engine, error) {
	var self *Engine
	g, e := newDual(db, policy, profile, pair, model, quota, func(t store.Turn, prompt string) (session.Stream, error) {
		if (t.Scope.Sender != profile.Owner.Sender && !(yolo && policy().Peer(t.Scope))) || !policy().Allows(t.Scope, true) {
			return nil, telegram.Denied
		}
		m := model
		if self != nil {
			m = self.Model()
		}
		if t.Model != "" {
			m = t.Model
		}
		ctx := claude.WithEffort(claude.WithLocalOnly(context.Background(), t.LocalOnly), t.Effort)
		id := claude.Identity{Name: t.Slot, Fingerprint: t.IdentityHash}
		if yolo {
			if self == nil || self.harness == nil || t.Scope.Bot != profile.Owner.Bot || t.Scope != profile.Owner && t.Scope.Kind != "topic" {
				return nil, telegram.Denied
			}
			if t.Backend == "codex" {
				if !self.routing || t.Slot != "codex" || t.IdentityHash != self.codex.Identity {
					return nil, telegram.Denied
				}
				return &codex.Stream{Config: self.codex, Model: m, Effort: t.Effort, Prompt: prompt, Thread: t.Thread, Prefix: func(key string) (string, string) { return db.CodexPrefix(t, key) }, Bind: func(thread string) error { return db.BindCodex(t, thread) }}, nil
			}
			if t.Backend == agy.Name {
				if !self.routing || t.Slot != agy.Name || t.IdentityHash != self.agy.Identity {
					return nil, telegram.Denied
				}
				prompt += "\n도구 출력은 먼저 검색·범위 지정·로컬 집계로 필요한 줄만 확인하세요(처음 약 3천 자). 필요하면 이어서 읽고, 전체 로그나 같은 파일을 반복 출력하지 마세요. 독립적인 짧은 조회는 한 번에 묶고, 일시 오류 후에는 이미 실행한 작업을 확인하세요."
				return &agy.Stream{Config: self.agy, Model: m, Prompt: prompt, Conversation: t.Thread, PromptHash: t.PromptHash, Bind: func(conversation, hash string) error { return db.BindAgy(t, conversation, hash) }}, nil
			}
			if t.Backend == claude.APIName {
				if !self.routing || t.Slot != claude.APIName {
					return nil, telegram.Denied
				}
				return self.api.Open(ctx, m, prompt, t.SessionID(), t.Resume)
			}
			if t.Backend != "" && t.Backend != "claude" {
				return nil, telegram.Denied
			}
			return pair.OpenOwner(ctx, id, m, prompt, t.SessionID(), t.Resume)
		}
		return pair.OpenAgent(ctx, id, m, prompt, t.Native, t.Resume, t.Scope != profile.Owner)
	})
	if e == nil {
		self = g
		g.model = model
		g.yolo = yolo
		if yolo {
			g.pool = session.NewDirect()
		}
		g.live = map[int64]*Live{}
	}
	return g, e
}
func newDual(db *store.Store, policy func() telegram.Policy, profile continuity.Profile, pair claude.Pair, model string, quota Quota, open func(store.Turn, string) (session.Stream, error)) (*Engine, error) {
	if model == "" || profile.Owner.Sender <= 0 || profile.Owner.Kind != "dm" || profile.Owner.Chat != profile.Owner.Sender || !pair.Valid() {
		return nil, claude.ErrAccount
	}
	g := New(db, policy, func(t store.Turn) (session.Stream, error) {
		prompt, ok := profile.Prompt(t.Scope)
		if !ok {
			return nil, telegram.Denied
		}
		if t.Instructions != "" {
			prompt = t.Instructions
		}
		return open(t, prompt)
	})
	g.admit = func(s telegram.Scope) bool {
		_, ok := profile.Prompt(s)
		return ok && s.Bot == profile.Owner.Bot && (s.Sender == profile.Owner.Sender || g.yolo && policy().Peer(s))
	}
	g.attach(profile)
	g.dual(profile.Owner, pair.IDs, quota)
	return g, nil
}
func (g *Engine) dual(owner telegram.Scope, ids [2]claude.Identity, quota Quota) {
	prepare := g.prepare
	pin := func(t *store.Turn) error {
		if (t.Scope.Sender != owner.Sender && !(g.yolo && g.policy().Peer(t.Scope))) || t.Scope.Bot != owner.Bot {
			return telegram.Denied
		}
		if t.Backend == "codex" {
			if !g.routing || !slices.Contains(g.codex.Models, t.Model) || g.db.PinCodex(t, g.codex.Identity) != nil {
				return claude.ErrAccount
			}
			return nil
		}
		if t.Backend == agy.Name {
			if !g.routing || !slices.Contains(g.agy.Models, t.Model) || agy.Blocked(g.agy.Home) || g.db.PinAgy(t, g.agy.Identity) != nil {
				return claude.ErrAccount
			}
			return nil
		}
		if t.Backend == claude.APIName {
			if !g.yolo || !g.routing || !slices.Contains(g.api.Models, t.Model) || g.db.PinAPI(t) != nil {
				return claude.ErrAccount
			}
			return nil
		}
		var choices [2]store.Candidate
		var loads [2]backend.Load
		if quota != nil && (!t.Resume || g.yolo) {
			loads = quota(ids)
		}
		for i, id := range ids {
			choices[i] = store.Candidate{Slot: id.Name, Hash: id.Fingerprint, Load: loads[i]}
		}
		e := g.db.Pin(t, choices)
		if errors.Is(e, store.NoAccount) {
			return claude.ErrAccount
		}
		return e
	}
	// Skill and memory reuse depend on the selected login's transcript.
	g.prepare = func(t *store.Turn) error {
		if err := pin(t); err != nil {
			return err
		}
		if g.yolo && g.routing && g.harness != nil {
			if err := g.db.PrepareSegment(t); err != nil {
				return claude.ErrAccount
			}
		}
		if prepare != nil {
			return prepare(t)
		}
		return nil
	}
}
