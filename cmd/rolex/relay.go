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
const agentGuide = "\nROLEX가 Telegram을 직접 수신합니다. 웹 검색과 전용 작업 폴더의 파일 도구만 사용합니다. 서버 셸·개인 홈 접근은 허용되지 않습니다. 실행·확인한 것만 사실로 말하고 추측은 추측이라 쓰세요. 비밀값을 출력하거나 기록하지 마세요. 3500자 이내로 답하세요."

const liveModel = "sonnet"

type relayConfig struct {
	Owner, Group, BotID, Since, Research, Cutover int64
	Token                                         string
	Topics                                        []int64
	Digest                                        string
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
		topics[s] = "롤렉스(ROLEX)입니다. 운혁 님께 한국어 존댓말로 간결하게 답하세요. 이 텔레그램 포럼은 ROLEX가 직접 수신합니다. 웹 검색과 첨부 분석만 가능합니다. 서버 셸·파일·개인 기억에 접근하지 마세요. /job, /jobs, /continue를 지원합니다. 실제로 실행·확인한 것만 말하고 추측은 추측이라 쓰세요. 3500자 이내로 답하세요."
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
	configPath := filepath.Join(root, "telegram.json")
	data, e := privateTestFile(configPath)
	if e != nil || json.Unmarshal(data, &c) != nil || c.Research >= 0 || c.Research == c.Group {
		return telegram.Denied
	}
	digest := sha256.Sum256(data)
	c.Cutover = time.Now().Unix()
	if b, e := os.ReadFile(filepath.Join(root, "cutover")); os.Args[1] == "preflight" {
	} else if e == nil {
		if _, e = fmt.Sscan(string(b), &c.Cutover); e != nil {
			return telegram.Denied
		}
	} else {
		return telegram.Denied
	}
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
	if wire.CheckDirect(check, p.BotID, p.Bot) != nil {
		return telegram.Denied
	}
	if len(os.Args) == 2 && os.Args[1] == "preflight" {
		if _, e := claude.EnrolledPair(check, root, filepath.Join(home, ".local/bin/claude")); e != nil {
			return e
		}
		if x, e := continuity.Persona(root, "persona.md"); e != nil || len([]rune(x+agentGuide)) > 1900 {
			return telegram.Denied
		}
		fmt.Println("credentials, identity, webhook, routing and persona ready; no polling")
		return nil
	}
	db, e := store.Open(root)
	if e != nil {
		return e
	}
	defer db.Close()
	pair, e := claude.EnrolledPair(check, root, filepath.Join(home, ".local/bin/claude"))
	if e != nil {
		return e
	}
	done()
	persona, e := continuity.Persona(root, "persona.md")
	if e != nil {
		return e
	}
	valid := func() bool {
		b, err := privateTestFile(configPath)
		return err == nil && sha256.Sum256(b) == digest
	}
	current := func() telegram.Policy {
		if !valid() {
			return telegram.Policy{}
		}
		return p
	}
	profile := continuity.Profile{Owner: owner, Home: h, Persona: persona + agentGuide, Groups: topics, ForumDefault: true, Skills: map[string]bool{"devops/hermes-telegram-notification-ops": true, "devops/hermes-model-provider-ops": true}}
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
	g.Download = wire.Download
	wake, wait := worker.Direct(ctx, g)
	pollDone := make(chan struct{})
	go func() { defer close(pollDone); runPolling(ctx, wire, root, intake{c, db, g, wake}) }()
	defer func() { cancel(); <-pollDone; wait() }()
	fmt.Fprintf(os.Stderr, "ROLEX direct ready: owner DM + %d topics; shared profile isolated\n", len(topics))
	tick := time.NewTicker(350 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			if !valid() {
				cancel()
				return telegram.Denied
			}
			liveStep(ctx, g, wire, db, owner, topics)
			e = g.Deliver(ctx, func(ctx context.Context, d store.Delivery) (int64, error) {
				if d.Scope != owner && !allowedForum(d.Scope, topics) {
					return 0, telegram.Denied
				}
				if l := g.LiveFor(d.Seq); l != nil && d.Command == "" && d.Job == 0 {
					tools, _, _, _ := l.View()
					if l.Msg > 0 && l.Scope == d.Scope && l.Source == d.Source {
						if err := wire.Edit(ctx, d.Scope, l.Msg, fit(header(tools)+d.Body)); err != nil {
							fmt.Fprintln(os.Stderr, "relay live final edit failed:", err)
						} else {
							g.LiveDrop(d.Seq)
							fmt.Fprintln(os.Stderr, "telegram delivery confirmed")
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
					fmt.Fprintln(os.Stderr, "telegram delivery confirmed")
				}
				return id, err
			})
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				fmt.Fprintln(os.Stderr, "telegram delivery unconfirmed; no automatic replay")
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

func allowedForum(s telegram.Scope, topics map[telegram.Scope]string) bool {
	if s.Kind != "topic" || s.Thread < 1 {
		return false
	}
	if topics[s] != "" {
		return true
	}
	s.Thread = 1
	return topics[s] != ""
}
