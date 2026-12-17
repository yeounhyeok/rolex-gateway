package codex

import (
	"context"
	"os"
	"path/filepath"
	"rolex/internal/backend"
	"strings"
	"testing"
	"time"
)

// Offline RPC trace: every event must be correlated by thread and turn.
func TestRPC(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake")
	e := os.WriteFile(bin, []byte(`#!/usr/bin/python3
import sys, json, os
tid="00000000-0000-0000-0000-000000000011"
def emit(**fields):
 print(json.dumps(fields),flush=True)
def event(method,**attrs):
 emit(method=method,params=dict(threadId=tid,turnId="t",**attrs))
for line in sys.stdin:
 m=json.loads(line)
 k=m["method"];p=m["params"]
 if k=="initialized":continue
 if k=="initialize":r={"userAgent":"fixture"}
 elif k=="account/read":r=dict(userId="uid",account=dict(type="chatgpt",email="tester@example.invalid"))
 elif k=="model/list":r={"data":[dict(model="gpt-fixture",isDefault=True,supportedReasoningEfforts=[dict(reasoningEffort="high")])]}
 elif k.startswith("thread/"):
  assert p["config"]["model_reasoning_effort"]=="high"
  assert p["config"]["tool_output_token_limit"]==2400
  assert p["config"]["model_auto_compact_token_limit"]==64000
  r=dict(model=p["model"],cwd=os.getcwd(),thread={"id":tid},approvalPolicy="never",sandbox={"type":"dangerFullAccess"})
 elif k=="turn/start":
  emit(id=m["id"],result=dict(turn={"id":"t"}))
  event("item/agentMessage/delta",delta="answer")
  if p["input"][-1]["text"]=="ok":assert p["effort"]=="high"
  if p["input"][-1]["text"]=="hang":continue
  event("item/completed",item=dict(type="agentMessage",phase="commentary",text="not final"))
  if p["input"][-1]["text"]=="reroute":
   event("model/rerouted",toModel="gpt-other")
  emit(method="model/rerouted",params=dict(threadId=tid,turnId="old",toModel="gpt-wrong"))
  if p["input"][-1]["text"] in ("ok","reroute"):
   event("item/completed",item=dict(type="agentMessage",phase="final_answer",text="answer"))
  emit(method="item/completed",params=dict(threadId="unrelated",turnId="t",item=dict(type="agentMessage",text="unrelated")))
  event("turn/completed",turn=dict(status="completed",id="t"))
  continue
 else:sys.exit()
 emit(id=m["id"],result=r)
`), 0700)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cfg, e := Probe(ctx, Config{Binary: bin, Home: dir, Dir: dir})
	if e != nil {
		t.Fatal(e)
	}
	var id string
	s := &Stream{Config: cfg, Effort: "high", Prompt: "test", Model: cfg.Default, Bind: func(v string) error { id = v; return nil }}
	for _, in := range []string{"ok", "reroute", "ok"} {
		want := "gpt-fixture"
		if in == "reroute" {
			want = "gpt-other"
		}
		r, err := s.Send(ctx, in, nil)
		if err != nil || r.Text != "answer" || id == "" || r.Model != want {
			t.Fatal("failure", r.Model, err)
		}
	}
	if _, e = s.Send(ctx, "no final", nil); e == nil {
		t.Fatal("commentary accepted")
	}
	s.Close()
	s = &Stream{Config: cfg, Prompt: "test", Model: cfg.Default, Thread: strings.Replace(id, "11", "22", 1)}
	if _, e = s.Send(ctx, "ok", nil); e != backend.ErrAccount {
		t.Fatal("wrong thread accepted", e)
	}
	s.Close()
	s = &Stream{Config: cfg, Prompt: "test", Model: cfg.Default, Thread: id}
	sub, stop := context.WithCancel(ctx)
	defer stop()
	if _, e = s.Send(sub, "hang", func(string) { stop() }); e == nil || ctx.Err() != nil {
		t.Fatal("interrupt failed")
	}
	s.Close()
}
