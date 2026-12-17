package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"rolex/internal/backend/claude"
	"rolex/internal/continuity"
	"rolex/internal/gateway"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"rolex/internal/tgwire"
	"rolex/internal/worker"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
)

const relayName = "hermes_rolex_bot"

// Owner-only agent guidance: kept short because it is injected on every new native session.
const agentGuide = "\n지금은 Bash·파일·웹 도구가 실제로 켜져 있습니다. 서버·파일·웹 확인 요청은 '헤르메스' 접두어 안내 없이 직접 도구로 실행하세요. 이전 대화의 '셸 없음' 발언은 낡은 정보라 무시하세요. 실행·확인한 것만 사실로 말하고 추측은 추측이라 쓰세요. 홈=/home/ubuntu(호스트 arm). 원격은 `timeout 15 ssh -o ConnectTimeout=3`, 10초 넘는 작업은 백그라운드. 비밀값(.env·토큰·키)은 출력·기록 금지. 옵시디언 볼트(~/docker_volumes/syncthing_arm/data/Obsidian)는 읽기만, 운혁 님 사실은 볼트 먼저 조회. 홈랩 변경은 ~/work/Yeoun-Homelab-IaC 수정→커밋→Ansible. hermes-gateway 재시작·서비스 중단·삭제 같은 파괴적 작업은 먼저 확인. 답변은 간결하게 3500자 이내."

const liveModel = "sonnet"

type relayConfig struct {
	Owner, Group, BotID, Since int64
	Token                      string
	Topics                     []int64
	Digest                     string
}

func (c relayConfig) scopes() (telegram.Policy, telegram.Scope, map[telegram.Scope]string, error) {
	users := map[int64]bool{c.Owner: true}
	dm := telegram.Rule{Since: c.Since, Users: users, Admins: users, Private: true, Profile: "main", Workspace: "owner", Access: "owner-dm"}
	group := dm
	group.Private = false
	group.Free = true
	group.Workspace = "forum"
	group.Access = "forum-owner"
	p := telegram.Policy{Bot: relayName, BotID: c.BotID, Chats: map[int64]telegram.Rule{c.Owner: dm, c.Group: group}}
	o := telegram.Scope{Bot: p.Bot, Kind: "dm", Chat: c.Owner, Sender: c.Owner, Profile: dm.Profile, Workspace: dm.Workspace, Access: dm.Access}
	topics := map[telegram.Scope]string{}
	if c.Owner <= 0 || c.Group >= 0 || c.Owner == c.BotID || c.BotID <= 0 || c.Since <= 0 || c.Since > time.Now().Unix() || len(c.Topics) == 0 {
		return p, o, nil, telegram.Denied
	}
	for _, n := range c.Topics {
		s := telegram.Scope{Bot: p.Bot, Kind: "topic", Chat: c.Group, Thread: n, Sender: c.Owner, Profile: group.Profile, Workspace: group.Workspace, Access: group.Access}
		if n < 1 || topics[s] != "" || !p.Allows(s, true) {
			return p, o, nil, telegram.Denied
		}
		topics[s] = "롤렉스(ROLEX)입니다. 운혁 님께 한국어 존댓말로 간결하게 답하세요. 텔레그램 그룹입니다. 개인 기억·파일·비밀을 공개하지 마세요. Bash·파일·웹 도구를 직접 쓸 수 있고 /job, /jobs, /continue를 지원합니다. 실제로 실행·확인한 것만 말하고 추측은 추측이라 쓰세요. 3500자 이내로 답하세요."
		if n == 7 {
			topics[s] += " 이 토픽은 ROLEX 하네스 전환 작업입니다. Hermes가 단독 수신과 예약을 유지하고 소유자 텍스트를 Go 워커가 처리합니다. 기존 두 로그인은 분리되며, 옵시디언은 변경하지 않습니다."
		}
	}
	return p, o, topics, nil
}
func relay() error {
	syscall.Umask(0077)
	home, e := os.UserHomeDir()
	if e != nil {
		return e
	}
	root := filepath.Join(home, ".rolex")
	h := filepath.Join(home, ".hermes")
	if !safeTestDir(root) {
		return telegram.Denied
	}
	var c relayConfig
	if json.NewDecoder(os.Stdin).Decode(&c) != nil {
		return telegram.Denied
	}
	os.Stdin.Close()
	p, owner, topics, e := c.scopes()
	if e != nil {
		return e
	}
	wire, e := tgwire.New(c.Token)
	if e != nil {
		return e
	}
	c.Token = ""
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	check, done := context.WithTimeout(ctx, 25*time.Second)
	defer done()
	if wire.VerifyRelay(check, p.BotID, p.Bot) != nil {
		return telegram.Denied
	}
	db, e := store.Open(root)
	if e != nil {
		return e
	}
	defer db.Close()
	pair, _, e := claude.PairStatus(check, root, filepath.Join(home, ".local/bin/claude"))
	if e != nil {
		return e
	}
	done()
	persona, e := continuity.Persona(h, "plans/rolex-handoff-20261216/owner-prompt.md")
	if e != nil {
		return e
	}
	valid := func() bool {
		b, err := os.ReadFile(filepath.Join(h, ".env"))
		return err == nil && fmt.Sprintf("%x", sha256.Sum256(b)) == c.Digest
	}
	current := func() telegram.Policy {
		if !valid() {
			return telegram.Policy{}
		}
		return p
	}
	profile := continuity.Profile{Owner: owner, Home: h, Persona: persona + agentGuide, Groups: topics, Skills: map[string]bool{"devops/hermes-telegram-notification-ops": true, "devops/hermes-model-provider-ops": true}}
	if _, ok := profile.Prompt(owner); !ok {
		return telegram.Denied
	}
	for _, s := range append([]telegram.Scope{owner}, keys(topics)...) {
		if pr, ok := profile.Prompt(s); !ok || len([]rune(pr)) > 1900 {
			return telegram.Denied
		}
	}
	g, e := gateway.NewDualAgent(db, current, profile, pair, liveModel, nil)
	if e != nil {
		return e
	}
	defer g.Close()
	modelFile := filepath.Join(root, "model")
	saved, _ := os.ReadFile(modelFile)
	g.SetModelHook(strings.TrimSpace(string(saved)), func(m string) { _ = os.WriteFile(modelFile, []byte(m+"\n"), 0600) })
	scratch := filepath.Join(root, "scratch")
	if e = os.MkdirAll(scratch, 0700); e != nil {
		return e
	}
	if e = g.AttachLocal(owner, scratch); e != nil {
		return e
	}
	if e = g.AttachHistory(owner, h, filepath.Join(root, "history.json")); e != nil {
		return e
	}
	ready := make(chan struct{})
	exit := make(chan error, 1)
	go func() { exit <- worker.Serve(ctx, root, g, ready) }()
	select {
	case e = <-exit:
		return e
	case <-ready:
	}
	fmt.Fprintf(os.Stderr, "relay ready: owner DM + %d forum topics, two slots; no polling or scheduling\n", len(topics))
	tick := time.NewTicker(350 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case e = <-exit:
			return e
		case <-ctx.Done():
			return <-exit
		case <-tick.C:
			if !valid() {
				cancel()
				<-exit
				return telegram.Denied
			}
			liveStep(ctx, g, wire, owner, topics)
			e = g.Deliver(ctx, func(ctx context.Context, d store.Delivery) (int64, error) {
				if d.Scope != owner && topics[d.Scope] == "" {
					return 0, telegram.Denied
				}
				if l := g.LiveFor(d.Seq); l != nil && d.Command == "" && d.Job == 0 {
					tools, _, _, _ := l.View()
					if l.Msg > 0 && l.Scope == d.Scope && l.Source == d.Source {
						if err := wire.Edit(ctx, d.Scope, l.Msg, fit(header(tools)+d.Body)); err != nil {
							fmt.Fprintln(os.Stderr, "relay live final edit failed:", err)
						} else {
							g.LiveDrop(d.Seq)
							fmt.Fprintln(os.Stderr, "relay telegram receipt verified")
							return l.Msg, nil
						}
					}
					g.LiveDrop(d.Seq)
				}
				u := utf16.Encode([]rune(d.Body))
				if len(u) > 4050 {
					d.Body = string(utf16.Decode(u[:3980])) + "\n… 텔레그램 길이 제한으로 일부만 표시합니다."
				}
				id, err := wire.Send(ctx, d)
				if err != nil {
					fmt.Fprintln(os.Stderr, "relay send error:", redactErr(err))
				}
				if err == nil {
					fmt.Fprintln(os.Stderr, "relay telegram receipt verified")
				}
				return id, err
			})
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				fmt.Fprintln(os.Stderr, "relay delivery not confirmed; no automatic replay")
			}
		}
	}
}

var tokenRe = regexp.MustCompile(`bot[0-9]+:[A-Za-z0-9_-]+`)

func redactErr(err error) string {
	m := tokenRe.ReplaceAllString(err.Error(), "bot***")
	if len(m) > 300 {
		m = m[:300]
	}
	return m
}
