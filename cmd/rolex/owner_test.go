package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"rolex/internal/backend"
	"rolex/internal/backend/claude"
	"rolex/internal/backend/codex"
	"rolex/internal/continuity"
	"rolex/internal/gateway"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"rolex/internal/tgwire"
	"strings"
	"testing"
	"time"
)

// No real Telegram, credentials or commands from chat. Verify the CLI contract via a stub.
func TestOwnerDefaults(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	bin := filepath.Join(dir, "stub")
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	must(os.WriteFile(bin, []byte(`#!/usr/bin/python3
import sys, os, json
a=sys.argv
home=os.environ["HOME"]
config=os.environ["CLAUDE_CONFIG_DIR"]
if a[1]=="auth":
 print(json.dumps(dict(loggedIn=True,authMethod='claude.ai',apiProvider='firstParty',orgId=os.path.basename(home),email='fixture@example.invalid',configDirectory=config)))
 sys.exit(0)
assert os.environ["CLAUDE_CODE_AUTO_COMPACT_WINDOW"]=="278048"
assert os.environ["CLAUDE_AUTOCOMPACT_PCT_OVERRIDE"]=="80"
assert config.startswith(home+"/test/accounts/") and os.getcwd()==os.path.dirname(config)+"/work"
assert a[a.index('--permission-mode')+1]=="bypassPermissions"
assert "--restricted" not in a and a[a.index("--add-dir")+1]==home
tools=a[a.index("--tools")+1].split(",")
assert all(k in tools for k in ("Read","Write","Edit","Bash","Glob","Grep"))
sid=a[-1]
for raw in sys.stdin:
 msg=json.loads(raw)
 assert msg['session_id']==sid
 history,_,current=str(msg['message']['content']).rpartition('[작업 현황 끝]')
 current=current.split('[현재 발신자의 요청]')[-1]
 if 'group-check' in current:
  assert 'passive-human' in str(msg) and 'passive-bot' in str(msg) and 'other-topic-ignored' not in str(msg)
 if 'Orchid' in current:assert 'Orchid local-only evidence' in str(msg)
 if 'Lotus' in current:assert 'Lotus local-only evidence' in str(msg)
 print(json.dumps(dict(type="system",subtype="init",session_id=sid,permissionMode="bypassPermissions",tools=tools)))
 if "background fixture" in current:
  assert "stream fixture" in history and "stream fixture" not in current
  import time
  for _ in range(17):
   print(json.dumps(dict(type="assistant",session_id=sid,message=dict(content=[dict(type="tool_use",name="Bash",input={"command":"secret-command"})]))))
  text="후속 검증을 진행합니다."
  print(json.dumps(dict(type="stream_event",session_id=sid,event=dict(delta=dict(type="text_delta",text=text)))))
  print(json.dumps(dict(type="assistant",session_id=sid,message=dict(content=[dict(type="text",text=text)]))),flush=True)
  for _ in range(150):
   if os.path.exists(home+"/background-released"):break
   time.sleep(.03)
 if "stream fixture" in current:
  import time
  print(json.dumps(dict(type="system",subtype="status",status="compacting",session_id=sid)),flush=True)
  for _ in range(150):
   if os.path.exists(home+"/compact-released"):break
   time.sleep(.03)
  print(json.dumps(dict(type="system",subtype="compact_boundary",session_id=sid)))
  print(json.dumps(dict(type="assistant",session_id=sid,message=dict(content=[dict(type="tool_use",name="Bash",input={"command":"secret-command"})]))))
  text="자료를 확인한 뒤 채택하겠습니다."
  print(json.dumps(dict(type="stream_event",session_id=sid,event=dict(delta=dict(type="text_delta",text=text)))))
  print(json.dumps(dict(type="assistant",session_id=sid,message=dict(content=[dict(type="text",text=text)]))),flush=True)
  def wait_for(stage):
   for _ in range(150):
    if os.path.exists(home+"/"+stage):return
    time.sleep(.03)
  wait_for("next-tool")
  print(json.dumps(dict(type="assistant",session_id=sid,message=dict(content=[dict(type="tool_use",name="Read")]))),flush=True)
  wait_for("next-text")
  print(json.dumps(dict(type="stream_event",session_id=sid,event=dict(delta=dict(type="text_delta",text="확인 결과")))),flush=True)
  wait_for("more-text")
  print(json.dumps(dict(type="stream_event",session_id=sid,event=dict(delta=dict(type="text_delta",text="입니다.")))))
  print(json.dumps(dict(type="assistant",session_id=sid,message=dict(content=[dict(type="text",text="확인 결과입니다.")]))),flush=True)
  for _ in range(100):
   if os.path.exists(home+"/released"):break
   time.sleep(.03)
 print(json.dumps(dict(type="result",subtype="success",session_id=sid,result="native "+sid,is_error=False,modelUsage={"claude-sonnet-5-5":{"contextWindow":1000000}})),flush=True)
`), 0700))
	root := filepath.Join(dir, "test")
	for _, slot := range []string{claude.First, claude.Second} {
		_, e := claude.Native(root, bin, slot, true)
		must(e)
	}
	ctx := context.Background()
	pair, _, e := claude.PairStatus(ctx, root, bin)
	must(e)
	cfg := relayConfig{ResearchMembers: map[int64]bool{44: false, 45: true}, Owner: 42, Group: -10, Research: -11, BotID: 100, Since: 1, Topics: []int64{1}, Cutover: 2}
	p, owner, topics, e := cfg.scopes()
	must(e)
	for _, name := range []string{"USER.md", "MEMORY.md"} {
		must(os.MkdirAll(filepath.Join(dir, "memories"), 0700))
		must(os.WriteFile(filepath.Join(dir, "memories", name), []byte("fixture"), 0600))
	}
	db, e := store.Open(filepath.Join(dir, "db"))
	must(e)
	defer db.Close()
	g, e := gateway.NewOwnerAgent(db, func() telegram.Policy { return p }, liveProfile(dir, owner, topics, "fixture"), pair, "claude-sonnet-5-5", nil)
	must(e)
	defer g.Close()
	must(g.AttachHistory(owner, dir, filepath.Join(dir, "manifest")))
	checks := map[int64]int{}
	guard := func(chat int64) func(context.Context) bool {
		return func(context.Context) bool { checks[chat]++; return true }
	}
	vault := filepath.Join(dir, "notebook")
	must(os.Mkdir(vault, 0700))
	must(os.WriteFile(filepath.Join(vault, "Orchid.md"), []byte("Orchid local-only evidence"), 0600))
	must(os.WriteFile(filepath.Join(vault, "Lotus.md"), []byte("Lotus local-only evidence"), 0600))
	g.PeerActive = func(_ context.Context, s telegram.Scope) bool { return s.Sender == 44 || s.Sender == 45 }
	must(g.AttachHarness(&continuity.Library{Notes: &continuity.Notebook{Vault: vault}}, topics, map[int64]func(context.Context) bool{-10: guard(-10), -11: guard(-11)}))
	must(g.EnableRouting(codex.Config{Default: "gpt-test", Models: []string{"gpt-test"}}))
	i := intake{cfg, db, g, func() {}}
	uid := int64(0)
	send := func(m telegram.Message) (bool, bool) {
		t.Helper()
		uid++
		m.ID = uid + 100
		u := tgwire.Incoming{ID: &uid, Message: &m}
		raw, e := json.Marshal(u)
		must(e)
		must(i.accept(u, raw))
		must(i.accept(u, raw))
		seen, e := db.Seen(p.Bot, uid)
		must(e)
		shared, e := db.ResearchSeen(uid)
		must(e)
		return seen, shared
	}
	msg := telegram.Message{Date: 4, Chat: telegram.Chat{ID: -11, Type: "supergroup", Forum: true}, From: telegram.User{ID: 42}, Thread: 617, Topic: true, Text: "ordinary talk"}
	if a, b := send(msg); a || b {
		t.Fatal("unaddressed")
	}
	msg.Text = "@" + relayName + " hello"
	msg.Entities = []telegram.Entity{{Type: "mention", Length: len(relayName) + 1}}
	other := msg
	other.From.ID = 43
	if a, b := send(other); a || b {
		t.Fatal("non-owner route")
	}
	other = msg
	other.From.Bot = true
	if a, b := send(other); a || b {
		t.Fatal("bot route")
	}
	other = msg
	other.ForwardOrigin = json.RawMessage(`{"type":"user"}`)
	if a, b := send(other); a || b {
		t.Fatal("forwarded")
	}
	other = msg
	other.Text = "/job@another_bot job"
	if a, b := send(other); a || b {
		t.Fatal("other bot")
	}
	out := func(m telegram.Message, command bool) string {
		t.Helper()
		if a, b := send(m); !a || b {
			t.Fatal("owner route")
		}
		if !command {
			must(g.Work(ctx))
		}
		var body string
		must(g.Deliver(ctx, func(_ context.Context, d store.Delivery) (int64, error) {
			if d.Scope.Chat != m.Chat.ID || d.Scope.Thread != m.Thread || d.Scope.Sender != m.From.ID {
				t.Fatal("destination")
			}
			if !command && d.ContextWindow != 258048 {
				t.Fatalf("delivery did not cap provider window: %d", d.ContextWindow)
			}
			body = d.Body
			return 1000 + uid, nil
		}))
		if !command && !strings.HasPrefix(body, "native ") {
			t.Fatal("native yolo", body)
		}
		return body
	}
	passive := msg
	passive.Date = time.Now().Unix()
	passive.Entities = nil
	passive.From = telegram.User{ID: 44, FirstName: "member"}
	passive.Text = "passive-human"
	if a, b := send(passive); a || b {
		t.Fatal("passive human triggered")
	}
	passive.From = telegram.User{ID: 45, Bot: true}
	passive.Text = "passive-bot"
	if a, b := send(passive); a || b {
		t.Fatal("passive bot triggered")
	}
	passive.Thread = 12
	passive.Text = "other-topic-ignored"
	if a, b := send(passive); a || b {
		t.Fatal("passive other triggered")
	}
	msg.Date = time.Now().Unix()
	msg.Text = "@" + relayName + " group-check"
	msg.Entities = nil
	first := out(msg, false)
	msg.Text = "reply"
	msg.Entities = nil
	msg.Reply = &telegram.Message{ID: 50, From: telegram.User{ID: 100, Bot: true}, Chat: msg.Chat, Thread: 617, Topic: true}
	if out(msg, false) != first {
		t.Fatal("old Hermes reply")
	}
	msg.Reply = nil
	edited := msg
	edited.Text = "태그 추가"
	if a, b := send(edited); a || b {
		t.Fatal("passive edit fixture")
	}
	edited.ID = uid + 100
	edited.Text = "ROLEX 확인"
	edited.Entities = []telegram.Entity{{Type: "text_mention", User: &telegram.User{ID: cfg.BotID, Bot: true}, Length: 5}}
	uid++
	must(i.accept(tgwire.Incoming{ID: &uid, Edited: &edited}, nil))
	if seen, e := db.Seen(p.Bot, uid); e != nil || !seen {
		t.Fatal("missed edited tag")
	}
	must(g.Work(ctx))
	must(g.Deliver(ctx, func(context.Context, store.Delivery) (int64, error) { return 771, nil }))
	uid++
	must(i.accept(tgwire.Incoming{ID: &uid, Edited: &edited}, nil))
	if seen, e := db.Seen(p.Bot, uid); e != nil || seen {
		t.Fatal("edit executed twice")
	}
	photo := msg
	photo.Text = ""
	photo.Caption = "🚀 @" + relayName + " 확인"
	photo.CaptionEntities = []telegram.Entity{{Type: "mention", Offset: 3, Length: len(relayName) + 1}}
	if out(photo, false) != first {
		t.Fatal("caption not addressed")
	}
	msg.Text = "/status@" + relayName
	if !strings.Contains(out(msg, true), "YOLO") {
		t.Fatal("missing status")
	}
	if checks[-10] != 0 || checks[-11] == 0 {
		t.Fatal("wrong guard")
	}
	msg.Text = "@" + relayName + " /model"
	msg.Entities = []telegram.Entity{{Type: "mention", Length: len(relayName) + 1}}
	if accepted, shared := send(msg); !accepted || shared {
		t.Fatal("picker intake")
	}
	var wire fakeUpdates
	var button string
	must(g.Deliver(ctx, func(_ context.Context, d store.Delivery) (int64, error) {
		if !d.Picker {
			t.Fatal("missing keyboard")
		}
		menu, e := g.Picker(d.Scope, d.Command, d.Seq, "home")
		must(e)
		button = menu.Keys[0][0].Data
		return 555, nil
	}))
	callback := telegram.Callback{ID: "query", Message: &telegram.Message{ID: 555, Date: 4, From: telegram.User{ID: 100, Bot: true}, Chat: msg.Chat, Thread: 617, Topic: true}, From: msg.From, Data: button}
	uid++
	must(i.direct(ctx, &wire, tgwire.Incoming{ID: &uid, Callback: &callback}, nil))
	if wire.acks != 1 || len(wire.menu.Keys) == 0 {
		t.Fatal("research click")
	}
	if v, e := db.ResearchSeen(uid); v || e != nil {
		t.Fatal("callback reached Hermes")
	}
	edits := liveEdits{}
	msg.Text = "@" + relayName + " stream fixture"
	if a, b := send(msg); !a || b {
		t.Fatal("stream")
	}
	end := make(chan error, 1)
	go func() { end <- g.Work(ctx) }()
	until := time.Now().Add(3 * time.Second)
	var preview *gateway.Live
	for time.Now().Before(until) && preview == nil {
		for _, l := range g.LiveTurns() {
			if l.View().Compacting {
				preview = l
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if preview == nil {
		t.Fatal("missing native compaction event")
	}
	edits.liveStep(ctx, g, &wire, db, owner, topics)
	if !strings.Contains(wire.body, "🧠 이전 대화 정리 중") {
		t.Fatal(wire.body)
	}
	initialID := preview.Msg
	preview.Edited = time.Now().Add(-liveGap)
	must(os.WriteFile(filepath.Join(dir, "compact-released"), nil, 0600))
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		ready := false
		for _, l := range g.LiveTurns() {
			v := l.View()
			if len(v.Tools) > 0 && v.Complete && v.Done.IsZero() {
				ready = true
			}
		}
		if ready {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	edits.liveStep(ctx, g, &wire, db, owner, topics)
	if strings.Contains(wire.body, "정리 중") || !strings.Contains(wire.body, "🔧 Bash") || !strings.HasSuffix(wire.body, "자료를 확인한 뒤 채택하겠습니다.") || strings.Contains(wire.body, "secret-command") {
		t.Fatal("shared live preview", wire.body)
	}
	if preview.Msg == initialID || wire.sends != 2 || wire.last.ProgressID == 0 || wire.last.Source != preview.Source || len(wire.deleted) != 1 || wire.deleted[0] != initialID {
		t.Fatal("first visible explanation should replace the silent placeholder", preview.Msg, wire.sends, wire.deleted)
	}
	advance := func(stage string, ready func(gateway.LiveView) bool) {
		t.Helper()
		must(os.WriteFile(filepath.Join(dir, stage), nil, 0600))
		until := time.Now().Add(3 * time.Second)
		for !ready(preview.View()) {
			if time.Now().After(until) {
				t.Fatal("missing stream stage", stage)
			}
			time.Sleep(10 * time.Millisecond)
		}
		preview.Edited = time.Now().Add(-liveGap)
		edits.liveStep(ctx, g, &wire, db, owner, topics)
	}
	firstID := preview.Msg
	advance("next-tool", func(v gateway.LiveView) bool { return v.ToolCount == 2 })
	if preview.Msg != firstID || wire.sends != 2 || !strings.Contains(wire.body, "🔧 Read") {
		t.Fatal("tool should edit in place", wire.body)
	}
	wire.failDelete = firstID
	advance("next-text", func(v gateway.LiveView) bool { return strings.HasSuffix(v.Text, "확인 결과") })
	wire.failDelete = 0
	secondID := preview.Msg
	if secondID == firstID || wire.sends != 3 || len(wire.deleted) != 2 || wire.deleted[1] != firstID || !strings.Contains(wire.body, "확인 ▍") {
		t.Fatal("new explanation did not move", wire.body, wire.deleted)
	}
	advance("more-text", func(v gateway.LiveView) bool { return v.Complete })
	if preview.Msg != secondID || wire.sends != 3 || len(wire.deleted) != 2 || !strings.HasSuffix(wire.body, "확인 결과입니다.") {
		t.Fatal("same explanation should finish in place", wire.body)
	}
	wire.deleted = nil
	must(os.WriteFile(filepath.Join(dir, "released"), nil, 0600))
	must(<-end)
	var sent store.Delivery
	var final int64
	must(g.Deliver(ctx, func(ctx context.Context, d store.Delivery) (int64, error) {
		id, err := sendResponse(ctx, g, &wire, d)
		sent, final = d, id
		cleanProgress(ctx, db, &wire, d, id)
		if len(wire.deleted) != 0 {
			t.Fatal("deleted before commit")
		}
		return id, err
	}))
	if final == preview.Msg || wire.last.ProgressID != 0 || wire.last.Source != preview.Source || !strings.Contains(wire.body, "🔧 Bash") || !strings.Contains(wire.body, "컨텍스트") {
		t.Fatal("expected a fresh, attributed final reply", wire.body)
	}
	wrong := sent
	wrong.Scope.Thread++
	cleanProgress(ctx, db, &wire, wrong, final)
	cleanProgress(ctx, db, &wire, sent, final+1)
	cleanProgress(ctx, db, &wire, sent, final)
	if len(wire.deleted) != 2 || !(wire.deleted[0] == firstID && wire.deleted[1] == secondID || wire.deleted[0] == secondID && wire.deleted[1] == firstID) {
		t.Fatal("wrong cleanup", wire.deleted)
	}
	checkLiveHandoff(t, ctx, dir, g, db, owner, topics, preview)
	personal := msg
	personal.Text = "@" + relayName + " 옵시디언 Orchid"
	out(personal, false)
	member := msg
	member.From = telegram.User{ID: 44}
	member.Text = "@" + relayName + " 옵시디언 Lotus"
	peerSession := out(member, false)
	if peerSession != first {
		t.Fatalf("member did not share topic session: got %s want %s", peerSession, first)
	}
	bot := member
	bot.From = telegram.User{ID: 45, Bot: true}
	bot.Text = "@" + relayName + " bot-shared"
	if got := out(bot, false); got != first {
		t.Fatalf("bot did not share topic session: got %s want %s", got, first)
	}
	if a, b := send(bot); !a || b {
		t.Fatal("expected durable loop suppression")
	}
	if _, err := db.Claim(p); err == nil {
		t.Fatal("bot loop")
	}
	for _, invalid := range []telegram.User{{ID: 45}, {ID: 44, Bot: true}, {ID: 100, Bot: true}} {
		member.From = invalid
		if a, b := send(member); a || b {
			t.Fatal("actor type mismatch")
		}
	}
	member.From = telegram.User{ID: 44}
	member.Text = "/model gpt-test"
	if !strings.Contains(out(member, true), "GPT-Test") {
		t.Fatal("member codex switch")
	}
	if !strings.Contains(out(member, true), "사용 중") {
		t.Fatal("member codex selection lost")
	}
	checkOwner := msg
	checkOwner.Text = "/status"
	if !strings.Contains(strings.ToLower(out(checkOwner, true)), "gpt-test") {
		t.Fatal("owner did not see shared topic model")
	}
	member.Chat.ID = -10
	if a, b := send(member); a || b {
		t.Fatal("cross-group member grant")
	}
	member.Chat = telegram.Chat{ID: 44, Type: "private"}
	if a, b := send(member); a || b {
		t.Fatal("member accessed DM")
	}
	msg.Entities = nil
	msg.Chat.ID = -10
	msg.Text = "same numeric topic"
	second := out(msg, false)
	if second == first || checks[-10] == 0 {
		t.Fatal("collision")
	}
	dm := telegram.Message{Date: 4, Chat: telegram.Chat{ID: 42, Type: "private"}, From: telegram.User{ID: 42}, Text: "hello"}
	if third := out(dm, false); third == first || third == second {
		t.Fatal("DM collision")
	}
	g.Limits = func(context.Context) backend.QuotaReport {
		return backend.QuotaReport{Codex: backend.QuotaWindows{FiveHour: backend.Remaining(28, time.Time{})}}
	}
	dm.Text = "/status"
	if a, b := send(dm); !a || b {
		t.Fatal("quota intake")
	}
	var status store.Delivery
	must(g.Deliver(ctx, func(_ context.Context, d store.Delivery) (int64, error) {
		status = d
		return 12001, nil
	}))
	if status.Body != store.QuotaPending || status.Job != 0 {
		t.Fatal(status)
	}
	var quotaWire fakeUpdates
	editQuota(ctx, g, &quotaWire, status.Scope, 12001, status.Seq, false)
	if !strings.Contains(quotaWire.menu.Text, "28%") || strings.Contains(quotaWire.menu.Text, "YOLO") || len(quotaWire.menu.Keys) != 1 {
		t.Fatal(quotaWire.menu)
	}
	dm.Text = "/usage"
	if body := out(dm, true); !strings.Contains(body, "토큰 사용량") || strings.Contains(body, "남은 한도") {
		t.Fatal(body)
	}
}
func TestProtectSharedReply(t *testing.T) {
	for _, secret := range []string{"password = abcdefgh", "12345678:0123456789abcdefghijklmnopqrs", "Bearer abcdefg123456789"} {
		if strings.Contains(sharedBody("content\n"+secret), secret) {
			t.Fatal("shared credential")
		}
	}
	if sharedBody("연구 결과 3건") != "연구 결과 3건" {
		t.Fatal("ordinary answer")
	}
}

type fakeUpdates struct {
	failDelete int64
	acks       int
	menu       telegram.Menu
	body       string
	last       store.Delivery
	deleted    []int64
	sends      int64
}

func (w *fakeUpdates) AnswerButton(context.Context, string, string) error { w.acks++; return nil }
func (w *fakeUpdates) EditMenu(_ context.Context, _ telegram.Scope, _ int64, m telegram.Menu) error {
	w.menu = m
	return nil
}
func (w *fakeUpdates) Send(_ context.Context, d store.Delivery) (int64, error) {
	w.body = d.Body
	w.last = d
	w.sends++
	return 899 + w.sends, nil
}
func (w *fakeUpdates) DeleteProgress(_ context.Context, s telegram.Scope, id int64) error {
	if w.last.Scope != s {
		return telegram.Denied
	}
	w.deleted = append(w.deleted, id)
	if id == w.failDelete {
		return context.DeadlineExceeded
	}
	return nil
}
func (w *fakeUpdates) Edit(_ context.Context, _ telegram.Scope, _ int64, body string) error {
	w.body = body
	return nil
}

// Only read and validate local skills. This never invokes a model, script or Telegram API.
func TestInstalledSkillInventory(t *testing.T) {
	if os.Getenv("ROLEX_SKILLS_TEST") != "yes" {
		t.SkipNow()
	}
	home, _ := os.UserHomeDir()
	cfg := relayConfig{Owner: 42, Group: -10, Research: -11, BotID: 100, Since: 1, Topics: []int64{1}, ResearchMembers: map[int64]bool{44: false, 45: true}}
	_, o, topics, err := cfg.scopes()
	if err != nil {
		t.Fatal(err)
	}
	p := liveProfile(filepath.Join(home, ".rolex"), o, topics, "ROLEX")
	n, fullChars, previewChars := 0, 0, 0
	for sc := range topics {
		if sc.Sender != 44 {
			continue
		}
		for k := range p.Skills {
			item, _, e := p.Skill(sc, k+"\ntest")
			if e != nil || len(item.Body) == 0 {
				t.Errorf("invalid skill %s", k)
			}
			preview, _, err := p.SkillContext(sc, k+"\n설치 상태 확인 및 오류 원인 분석")
			exact, _, eFull := p.SkillContext(sc, k+"::*\ntest")
			if err != nil || eFull != nil || exact.Body != item.Body || preview.Body == "" {
				t.Fatalf("skill selection failed: %s", k)
			}
			fullChars += len([]rune(item.Body))
			previewChars += len([]rune(preview.Body))
			n++
		}
	}
	t.Logf("inventory benchmark original=%d selected=%d", fullChars, previewChars)
	if n < 175 {
		t.Fatal(n)
	}
	t.Log("full skill bodies read", n)
}
