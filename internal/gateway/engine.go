// Package gateway connects authenticated updates, durable turns and native sessions.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"rolex/internal/backend"
	"rolex/internal/backend/agy"
	"rolex/internal/backend/claude"
	"rolex/internal/backend/codex"
	"rolex/internal/continuity"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"sync"
	"time"
)

type lane struct {
	scope telegram.Scope
	job   int64
}
type run struct {
	models modelCatalog
	seq    int64
	cancel context.CancelFunc
}
type Factory func(store.Turn) (session.Stream, error)
type Sender func(context.Context, store.Delivery) (int64, error)
type Engine struct {
	RestartCheck   func(context.Context) error
	restartPending bool
	draining       bool
	Typing         func(context.Context, telegram.Scope) error
	pulses         map[[2]int64]time.Time
	PeerActive     func(context.Context, telegram.Scope) bool
	routing        bool
	modelCatalog
	Limits        func(context.Context) backend.QuotaReport
	ClaudeRefused func(claude.Identity, bool)
	harness       *harness
	yolo          bool
	RecallPath    string
	Refresh       func() continuity.Profile
	Media         *Media
	Download      func(context.Context, string) ([]byte, error)
	history       *privateHistory
	local         *LocalTools
	db            *store.Store
	policy        func() telegram.Policy // immutable snapshots
	open          Factory
	pool          *session.Pool
	mu            sync.Mutex
	active        map[lane]run
	delivering    sync.Mutex
	prepare       func(*store.Turn) error
	admit         func(telegram.Scope) bool
	mmu           sync.Mutex
	model         string
	saveModel     func(string)
	live          map[int64]*Live // nil unless the agent engine enables streaming
}

func New(db *store.Store, p func() telegram.Policy, open Factory) *Engine {
	return &Engine{db: db, policy: p, open: open, pool: session.New(), active: make(map[lane]run)}
}
func Claude(resolve func(telegram.Scope) (claude.Config, bool)) Factory {
	return func(t store.Turn) (session.Stream, error) {
		cfg, ok := resolve(t.Scope)
		if !ok {
			return nil, telegram.Denied
		}
		return cfg.Open(t.Native, t.Resume)
	}
}

// Serialize claim + registration against stop, but never hold this lock over CLI IO.
func (g *Engine) Ingest(u telegram.Update) (store.Action, error) {
	return g.ingest(u, false)
}

// Consume is the durable polling boundary. A transient policy outage must
// return an invalid policy, never a permissive fallback or an empty grant.
func (g *Engine) Consume(u telegram.Update) (store.Action, error) { return g.ingest(u, true) }
func (g *Engine) ingest(u telegram.Update, polling bool) (store.Action, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.draining {
		return store.Action{}, context.Canceled
	}
	p := g.policy()
	if polling && (p.Bot == "" || p.BotID <= 0 || len(p.Chats) == 0 || u.Message == nil || u.ID < 0) {
		return store.Action{}, errors.New("poll policy or update unavailable")
	}
	a, e := g.accept(p, u)
	if polling && errors.Is(e, telegram.Denied) {
		return g.db.Ignore(p.Bot, u.ID)
	}
	return a, e
}
func (g *Engine) accept(p telegram.Policy, u telegram.Update) (store.Action, error) {
	in, e := p.Admit(u)
	if e != nil {
		return store.Action{}, e
	}
	if g.admit != nil && !g.admit(in.Scope) {
		return store.Action{}, telegram.Denied
	}
	if g.yolo && in.Command == "" && !in.Wait && p.Allows(in.Scope, true) && !p.Chats[in.Scope.Chat].PeerBots[in.Scope.Sender] {
		in.Interrupt = true
	}
	// A direct reply to the shared bot can predate ROLEX or belong to Hermes.
	// Keep the addressed request, never inherit a foreign job or quoted text.
	if g.yolo && in.Scope.Access == "research-owner" && in.Command == "" && in.ReplyID > 0 {
		known, err := g.db.KnownReply(in)
		if err != nil {
			return store.Action{}, err
		}
		if !known {
			in.ReplyID = 0
		}
	}
	if in.Command == "/restart" && g.RestartCheck == nil {
		return store.Action{}, telegram.Denied
	}
	if in.Command == "/skill" && g.prepare == nil {
		return store.Action{}, telegram.Denied
	}
	if in.Command == "/status" && in.Text == "" && g.routing && g.Limits != nil {
		in.Reply = store.QuotaPrivate
		if g.canReadLimits(in.Scope) {
			in.Reply = store.QuotaPending
		}
		return g.db.Accept(in)
	}
	if in.Command == "/history" {
		return g.queueHistory(in)
	}
	if (in.Command == "/backend" || in.Command == "/default" || in.Command == "/reasoning") && !g.routing {
		return store.Action{}, telegram.Denied
	}
	if in.Command == "/usage" && !g.routing {
		return store.Action{}, telegram.Denied
	}
	if g.routing && (in.Command == "/usage" || in.Command == "/default" || in.Command == "/reasoning" || in.Command == "/backend" || in.Command == "/model" || in.Command == "/new" || in.Command == "/status" && in.Text == "") {
		if e = g.routeReply(&in); e != nil {
			return store.Action{}, e
		}
	} else if in.Command == "/status" && in.Text == "" && g.live != nil {
		in.Reply = "ROLEX · Telegram 직접 수신 · 설정 모델 " + g.Model()
	}
	if in.Command == "/status" && in.Text == "" && g.restartPending {
		in.Reply += "\n🔄 ROLEX 재시작 대기 중"
	}
	if in.Command == "/status" && in.Reply != "" && g.yolo {
		in.Reply += "\nYOLO 기본 · 셸 실행 · 파일 읽기 및 수정"
	}
	if in.Command == "/status" && in.Reply != "" && g.yolo && in.Scope.Access == "research-owner" {
		in.Reply += "\nResearch Library 617 · 토픽별 공용 대화와 모델 · 로컬 노트 및 스킬 · 최종 답변 공개"
	}
	if in.Command == "/status" && in.Reply != "" && g.harness != nil && in.Scope.Profile == "main" {
		in.Reply += "\n로컬 자료 검색 · 기존 대화, 스킬, 홈랩 문서"
	}
	if in.Command == "/model" && !g.routing {
		g.modelReply(&in)
	}
	if in.Command == "/stop" && in.Text == "" && g.history != nil && in.Scope == g.history.reader.Owner {
		clear(g.history.pending)
	}
	switch in.Command {
	case "/tool", "/approve", "/deny":
		if !g.localAllows(in.Scope) || (in.Command == "/tool" && !localOp(in.Text)) {
			return store.Action{}, telegram.Denied
		}
	}
	// The store only asks for counters of rows in this exact scope.
	// Intake holds g.mu, so don't call LiveFor or block on a worker.
	a, e := g.db.AcceptWithActivity(in, func(seq int64) (int, time.Time, time.Time) {
		if l := g.live[seq]; l != nil && l.Scope == in.Scope {
			l.mu.Lock()
			defer l.mu.Unlock()
			return l.toolCount, l.lastTool, l.Started
		}
		return 0, time.Time{}, time.Time{}
	})
	if e == nil && a.Stop && a.StopActive {
		if old, ok := g.active[lane{in.Scope.SessionScope(), a.StopLane}]; ok && old.seq < a.Seq && (a.StopSeq == 0 || old.seq == a.StopSeq) {
			if in.Interrupt && g.live[old.seq] != nil {
				g.live[old.seq].close("↪ 새 메시지를 반영해 이어갑니다.")
			}
			old.cancel()
		}
	}
	if e == nil {
		if in.Command == "/stop" && in.Text == "" {
			g.closeQueued(in.Scope)
		}
		g.noteQueued(in, a)
	}
	return a, e
}

// Work processes one ready item. sql.ErrNoRows means idle.
func (g *Engine) Work(parent context.Context) error { return g.WorkLane(parent, store.Any) }
func (g *Engine) WorkLane(parent context.Context, laneType store.Lane) error {
	g.mu.Lock()
	if e := parent.Err(); e != nil {
		g.mu.Unlock()
		return e
	}
	t, e := g.db.ClaimLaneResolved(g.policy(), laneType, g.resolveModel)
	if e != nil || t.Native == "" && t.Command != "/approve" {
		g.mu.Unlock()
		return e
	}
	if g.routing && t.Backend == "" {
		t.Backend = "claude"
		t.Model = g.Model()
	}
	if g.routing {
		t.Effort = g.effectiveEffort(t.Backend, t.Model, t.Effort)
	}
	claimed := time.Now()
	k := lane{t.Scope.SessionScope(), t.Job}
	limit := 6 * time.Hour
	if t.Job > 0 || t.Followup {
		limit = 72 * time.Hour
	}
	ctx, cancel := context.WithTimeout(parent, limit)
	models := g.modelCatalog
	g.active[k] = run{models: models, seq: t.Seq, cancel: cancel}
	g.mu.Unlock()
	defer func() {
		cancel()
		g.mu.Lock()
		if g.active[k].seq == t.Seq {
			delete(g.active, k)
		}
		g.mu.Unlock()
	}()
	if t.Command == "/approve" {
		return g.runLocal(ctx, t)
	}
	priv := t.Job > 0 || t.Command != ""
	accountUnavailable := func() error {
		g.pool.Discard(t.PoolKey())
		fmt.Fprintf(os.Stderr, "seq=%d slot=%s account unavailable\n", t.Seq, t.Slot)
		e := g.db.AccountUnavailable(t)
		if errors.Is(e, store.Stale) && ctx.Err() != nil {
			return nil
		}
		return e
	}
	if g.prepare == nil && t.Command == "/skill" {
		return g.db.Reject(t)
	}
	if !g.AudienceOK(ctx, t.Scope) {
		return g.db.ForumUnavailable(t)
	}
	var delta func(string)
	if t.Job > 0 || t.Command == "" || t.Followup {
		if lv := g.startLive(t, claimed); lv != nil {
			delta = lv.add
			ctx = backend.WithTextComplete(ctx, lv.completeText)
			defer func() {
				if ctx.Err() != nil {
					lv.close("⛔ 중단되었습니다.")
				}
				lv.finish()
			}()
		}
	}
	if g.Typing != nil {
		go g.keepTyping(ctx, t.Scope, 3200*time.Millisecond)
	}
	for _, m := range t.Merged {
		g.closeLive(m, "↪ 다음 답변에 함께 반영했습니다.")
	}
	var mediaNote string
	if t.FileID != "" {
		var dir string
		if g.Media != nil {
			dir, e = os.MkdirTemp(g.Media.Root, "incoming-")
			if e != nil {
				return g.db.MediaFailure(t)
			}
			defer os.RemoveAll(dir)
		}
		ctx, mediaNote, e = g.receive(ctx, &t, dir)
		if e != nil {
			if ctx.Err() != nil && parent.Err() != nil {
				return nil
			}
			if errors.Is(e, errSpeech) {
				e = g.db.SpeechFailure(t)
			} else {
				e = g.db.MediaFailure(t)
			}
			if errors.Is(e, store.Stale) && ctx.Err() != nil {
				return nil
			}
			return e
		}
	}
	original := t.Text
	t.Question = original
	t.Learn = g.yolo && g.routing && !g.policy().Chats[t.Scope.Chat].PeerBots[t.Scope.Sender]
	if g.prepare != nil {
		if err := g.prepare(&t); err != nil {
			if errors.Is(err, claude.ErrAccount) && g.policy().Allows(t.Scope, priv) {
				return accountUnavailable()
			}
			if errors.Is(err, telegram.Denied) && g.policy().Allows(t.Scope, priv) {
				return g.db.Reject(t)
			}
			g.pool.Discard(t.PoolKey())
			if e = g.db.Block(t); e != nil {
				return e
			}
			return err
		}
	}
	if g.harness != nil {
		// Match skills, notes and lessons against the actual handoff. The
		// transport header (ROLEX, log path, retry policy) is not a search query.
		if t.Followup {
			if _, handoff, ok := strings.Cut(original, "\n인계 내용 · "); ok {
				original = handoff
			}
		}
		g.ground(ctx, &t, original)
		if t.Learn {
			g.applyLessons(&t, original)
		}
		if g.routing {
			h, e := g.db.AwaitHandoff(ctx, t)
			if e != nil {
				if ctx.Err() != nil {
					if err := g.db.Reject(t); err != nil && !errors.Is(err, store.Stale) {
						return err
					}
					return nil
				}
				return g.db.Reject(t)
			}
			interrupted, err := g.db.InterruptedContext(t)
			if err != nil {
				return g.db.Reject(t)
			}
			if t.Scope.Access == "research-owner" && (t.Command == "" || t.Command == "/skill" || t.Command == "/job") {
				q := strings.ReplaceAll(original, "@"+t.Scope.Bot, "")
				deep := store.TopicRecall(q)
				room, err := g.db.TopicContext(&t, continuity.Terms(q), deep)
				if err != nil {
					fmt.Fprintln(os.Stderr, "topic context read failed")
				} else {
					fmt.Fprintf(os.Stderr, "seq=%d topic_chars=%d expanded=%t\n", t.Seq, len([]rune(room)), deep)
					hint := g.topicGuide(&t, deep)
					if t.Followup {
						t.Text = room + t.Text + "\n" + hint
					} else {
						t.Text = room + hint + "[현재 발신자의 요청]\n" + g.speakerLabel(t) + t.Text
					}
				}
			}
			if g.live != nil && (h != "" || interrupted != "") {
				fmt.Fprintf(os.Stderr, "seq=%d handoff_chars=%d interrupted_chars=%d\n", t.Seq, len([]rune(h)), len([]rune(interrupted)))
			}
			work, err := g.db.BackgroundContext(&t)
			if err != nil {
				return g.db.Reject(t)
			}
			if work != "" {
				fmt.Fprintf(os.Stderr, "seq=%d work_context_chars=%d\n", t.Seq, len([]rune(work)))
			}
			t.Text = h + interrupted + work + t.Text
		}
		// agy has a fixed tool set. A per-request search hint does not
		// require tearing down the CLI and losing its warm conversation.
		if t.Backend == agy.Name && t.LocalOnly {
			t.Text = "[이번 요청은 로컬 자료만 확인하세요. 외부 웹 검색에 보내지 마세요.]\n" + t.Text
		}
		ctx = backend.WithLocalOnly(ctx, t.LocalOnly && t.Backend != agy.Name)
	}
	if mediaNote != "" {
		t.Text = mediaNote + t.Text
	}
	prepared := time.Now()
	toolCount := 0
	firstMS := int64(-1)
	cold := false
	if delta != nil || t.Learn {
		emit := delta
		delta = func(piece string) {
			if strings.HasPrefix(piece, backend.ToolMark) {
				toolCount++
			} else if firstMS < 0 && piece != backend.CompactStart && piece != backend.CompactEnd && strings.TrimSpace(piece) != "" {
				firstMS = time.Since(claimed).Milliseconds()
			}
			if emit != nil {
				emit(piece)
			}
		}
	}
	if g.routing && g.yolo {
		marker := fmt.Sprintf("[ROLEX 요청 %d]", t.Seq)
		if t.Followup {
			t.Text = t.Text + "\n" + marker
		} else {
			t.Text = marker + "\n" + t.Text
		}
	}
	var exportDir string
	if g.Media != nil && g.yolo && g.routing {
		exportDir, e = g.Media.startExport(&t)
		if e != nil {
			return g.db.MediaFailure(t)
		}
		defer func() {
			if t.Export == "" {
				os.RemoveAll(exportDir)
			}
		}()
	}
	account := t.Slot
	// Each Codex app-server has its own stdio and pinned thread.
	if t.Backend == "codex" {
		account = "codex:" + t.Native
		ctx = codex.WithInterrupted(ctx, func(step []byte) {
			if err := g.db.RecordInterrupted(t, step); err != nil {
				fmt.Fprintf(os.Stderr, "seq=%d partial usage unavailable\n", t.Seq)
			}
		})
	}
	// Each Antigravity process owns one conversation, so chats never evict each other.
	if t.Backend == agy.Name {
		account = "agy:" + t.Native
	}
	result, err := g.pool.Turn(ctx, t.PoolKey(), account, func() (session.Stream, error) {
		if !g.policy().Allows(t.Scope, priv) {
			return nil, telegram.Denied
		}
		cold = true
		return g.open(t)
	}, t.Text, delta, func() error {
		if !g.policy().Allows(t.Scope, priv) {
			return telegram.Denied
		}
		return ctx.Err()
	})
	if !g.policy().Allows(t.Scope, priv) || errors.Is(err, telegram.Denied) {
		g.pool.Discard(t.PoolKey())
		e = g.db.Block(t)
		if errors.Is(e, store.Stale) && ctx.Err() != nil {
			return nil
		}
		return e
	}
	if errors.Is(err, claude.ErrAccount) {
		if g.ClaudeRefused != nil && t.Backend == "claude" && t.IdentityHash != "" {
			g.ClaudeRefused(claude.Identity{Name: t.Slot, Fingerprint: t.IdentityHash}, false)
		}
		return accountUnavailable()
	}
	var failure *backend.Failure
	errors.As(err, &failure)
	if g.ClaudeRefused != nil && t.Backend == "claude" {
		auth := errors.Is(err, claude.ErrAuthRefresh) || failure != nil && failure.Code == "auth_interrupted"
		limit := errors.Is(err, claude.ErrLimit) || failure != nil && (failure.Code == "limit_interrupted" || failure.Code == "rate_limited")
		if auth || limit {
			g.ClaudeRefused(claude.Identity{Name: t.Slot, Fingerprint: t.IdentityHash}, limit)
		}
	}
	if errors.Is(err, claude.ErrAuthRefresh) || errors.Is(err, claude.ErrLimit) {
		fmt.Fprintf(os.Stderr, "seq=%d slot=%s provider_refusal=%v\n", t.Seq, t.Slot, err)
		return g.db.ProviderRefused(t, errors.Is(err, claude.ErrLimit))
	}
	if t.Backend == agy.Name && errors.Is(err, agy.ErrCapacityRefused) && ctx.Err() == nil {
		fmt.Fprintf(os.Stderr, "seq=%d slot=agy provider_refusal=capacity\n", t.Seq)
		return g.db.ProviderRefused(t, false)
	}
	confirmed := err == nil && ctx.Err() == nil
	if g.live != nil {
		fmt.Fprintf(os.Stderr, "seq=%d slot=%s confirmed=%t resume=%t cold=%t prepare_ms=%d first_text_ms=%d total_ms=%d\n", t.Seq, t.Slot, confirmed, t.Resume, cold, prepared.Sub(claimed).Milliseconds(), firstMS, time.Since(claimed).Milliseconds())
	}
	if !confirmed {
		code := "no_result"
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			t.Failure = "작업 시간 제한에 도달했습니다."
			code = "timeout"
		case t.Backend == agy.Name:
			t.Failure = agyFailure(err, &code)
		case failure != nil:
			code = failure.Code
			switch code {
			case "codex_refreshed":
				t.Failure = "Codex 인증 오류 후 갱신을 요청하고 등록 계정을 다시 확인했습니다."
			case "codex_auth":
				t.Failure = "Codex 인증 오류입니다. 서버 터미널에서 ~/rolex_login.sh codex 로 로그인을 확인해 주세요."
			case "invalid_model":
				t.Failure = "선택한 Claude 모델을 사용할 수 없습니다. /model 에서 변경해 주세요."
			case "max_turns":
				t.Failure = "도구 호출 한도에 도달했습니다."
			case "model_error":
				t.Failure = "Claude가 응답을 완료하기 전에 오류를 반환했습니다."
			case "auth_interrupted":
				t.Failure = "응답 도중 Claude 인증 갱신에 실패했습니다."
			case "limit_interrupted":
				t.Failure = "응답 도중 Claude 사용 한도에 도달했습니다."
			case "provider_busy":
				t.Failure = "Claude 서버가 일시적으로 요청을 처리하지 못했습니다."
			case "rate_limited":
				t.Failure = "Claude 요청이 일시적으로 제한됐습니다(429)."
			case "access_denied":
				t.Failure = "Claude가 이 요청의 접근을 거부했습니다(403)."
			case "context_full":
				t.Failure = "Claude의 입력 길이 한도에 도달했습니다. /new 로 새 대화를 열 수 있습니다."
			default:
				t.Failure = "Claude 연결에서 정상적인 완료 응답을 받지 못했습니다."
			}
		case t.Backend == "codex":
			t.Failure = "Codex에서 완료 응답을 받지 못했습니다."
		}
		fmt.Fprintf(os.Stderr, "seq=%d failure=%s\n", t.Seq, code)
	}
	t.Compacted = result.Compacted
	t.LastUsage, t.Retained = result.LastUsage, result.Retained
	if confirmed && g.routing {
		t.ModelLabel = models.answerModelLabel(t.Backend, result.Model, t.Model)
		t.ContextWindow = backend.ContextCap
		if result.ContextWindow > 0 {
			t.ContextWindow = min(t.ContextWindow, result.ContextWindow)
		}
	}
	elapsed := time.Since(prepared).Milliseconds()
	if confirmed && exportDir != "" {
		if files, err := os.ReadDir(exportDir); err == nil && len(files) > 0 {
			t.Export = filepath.Base(exportDir)
		}
	}
	t.Tools = toolCount > 0
	t.ToolEvents, t.ElapsedMS = toolCount, elapsed
	e = g.db.Finish(t, result.Text, result.Usage, confirmed)
	if e != nil {
		t.Export = ""
	}
	if e == nil && t.Plan.Kind != "" && (t.Backend != "codex" || result.Model == t.Model || !confirmed) {
		if err := g.db.RecordPlan(t, t.Plan, result.Usage, confirmed, elapsed, toolCount); err != nil {
			fmt.Fprintln(os.Stderr, "plan measurement unavailable")
		}
	}
	if e != nil || !confirmed {
		g.pool.Discard(t.PoolKey())
	}
	if errors.Is(e, store.Stale) && ctx.Err() != nil {
		return nil
	}
	if e != nil {
		return e
	}
	return err
}

// Deliver uses only the persisted origin. Do not retry ambiguous sends.
func (g *Engine) Deliver(ctx context.Context, send Sender) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if !g.delivering.TryLock() {
		return errors.New("delivery busy")
	}
	defer g.delivering.Unlock()
	d, e := g.db.TakeDelivery()
	if e != nil {
		return e
	}
	// The delivery is single-use, even on rejection or ambiguous transport failure.
	if g.Media != nil && d.Export != "" && filepath.Base(d.Export) == d.Export && strings.HasPrefix(d.Export, fmt.Sprintf("%d-", d.Seq)) {
		defer os.RemoveAll(filepath.Join(g.Media.Root, "outgoing", d.Export))
	}
	if !g.AudienceOK(ctx, d.Scope) {
		if d.Command == "/history" || d.Command == "/memory" || d.Command == "/restart" {
			return g.db.CompleteDelivery(d, 0, true)
		}
		d.ModelLabel = ""
		d.Export = ""
		d.Body = "포럼 이용 권한을 확인할 수 없어 답변을 보호했습니다. DM에서 다시 요청해 주세요."
	}
	if d.Command == "/history" && !g.renderHistory(ctx, &d) {
		return g.db.CompleteDelivery(d, 0, true)
	}
	if ((d.Command == "/tool" || d.Command == "/approve" || d.Command == "/deny") && !g.localAllows(d.Scope)) || (g.admit != nil && !g.admit(d.Scope)) || !g.policy().Allows(d.Scope, d.Job > 0 || d.Command != "") {
		return g.db.CompleteDelivery(d, 0, true)
	}
	sending := time.Now()
	if d.Command == "/status" && d.Body == store.QuotaPending && !g.canReadLimits(d.Scope) {
		return g.db.CompleteDelivery(d, 0, true)
	}
	id, err := send(ctx, d)
	if g.routing {
		fmt.Fprintf(os.Stderr, "seq=%d delivery_ms=%d\n", d.Seq, time.Since(sending).Milliseconds())
	}
	if err != nil || id <= 0 {
		id = 0
		if err == nil {
			err = errors.New("missing message id")
		}
	}
	if e = g.db.CompleteDelivery(d, id, false); e != nil {
		return e
	}
	if err == nil && d.Command == "/restart" && d.RestartAckID == 0 {
		g.mu.Lock()
		g.restartPending = true
		g.mu.Unlock()
	}
	return err
}
func (g *Engine) speakerLabel(t store.Turn) string {
	if !t.Scope.SharedTopic() || t.Followup {
		return ""
	}
	name := g.db.SpeakerOf(t.Scope, t.Source)
	role := "공동연구 멤버"
	switch {
	case g.history != nil && t.Scope.Sender == g.history.reader.Owner.Sender:
		role = "운영자 · 여운혁 님"
	case g.policy().Chats[t.Scope.Chat].PeerBots[t.Scope.Sender]:
		role = "등록된 봇"
	}
	if name == "" {
		return "[발신자: " + role + "]\n"
	}
	return "[발신자: " + name + " (" + role + ")]\n"
}

func (g *Engine) Close() {
	g.mu.Lock()
	for _, a := range g.active {
		a.cancel()
	}
	g.mu.Unlock()
	g.pool.Close()
	if g.local != nil {
		g.local.root.Close()
	}
}
