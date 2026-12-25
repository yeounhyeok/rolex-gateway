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
	if err := os.Mkdir(filepath.Join(dir, ".codex"), 0700); err != nil {
		t.Fatal(err)
	}
	modelCache := `{"models":[{"slug":"gpt-fixture","context_window":272000,"max_context_window":872000,"effective_context_window_percent":95}]}`
	if err := os.WriteFile(filepath.Join(dir, ".codex", "models_cache.json"), []byte(modelCache), 0600); err != nil {
		t.Fatal(err)
	}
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
 elif k=="account/read":
  if p["refreshToken"]:
   with open("refresh","a") as f:f.write("R")
  r=dict(userId="uid",account=dict(type="chatgpt",email="tester@example.invalid"))
 elif k=="model/list":
  if not p.get("cursor"):
   r={"data":[dict(model="gpt-fixture",displayName="GPT-Fixture",isDefault=True,inputModalities=["text","image","audio"],supportedReasoningEfforts=[dict(reasoningEffort="high")]),dict(model="gpt-hidden",hidden=True)],"nextCursor":"next"}
  else:
   assert p["cursor"]=="next"
   r={"data":[dict(model="gpt-second",displayName="GPT-Latest",supportedReasoningEfforts=[dict(reasoningEffort="low")]),dict(model="gpt-fixture")]}
 elif k=="config/read":
  assert p["cwd"]==os.getcwd() and not p["includeLayers"]
  r=dict(config=dict(model_context_window=500000 if os.path.exists("override") else None))
 elif k.startswith("thread/"):
  if k=="thread/fork":
   assert p["lastTurnId"]==tid.replace("11","77") and p["excludeTurns"] and p["threadId"]!=tid
   if p["threadId"].endswith("33"):
    emit(id=m["id"],error=dict(code=-32601,message="unsupported"))
    continue
  if k=="thread/start": assert "threadId" not in p and "lastTurnId" not in p
  assert p["config"]["model_reasoning_effort"]=="high"
  assert p["config"]["tool_output_token_limit"]==1800
  assert p["config"]["model_auto_compact_token_limit"]==206438
  assert p["config"]["model_context_window"]==271630
  assert p["config"]["model_auto_compact_token_limit_scope"]=="total"
  assert p["config"]["model_post_turn_compact_threshold_percent"]==80
  r=dict(model=p["model"],cwd=os.getcwd(),thread={"id":tid},approvalPolicy="never",sandbox={"type":"dangerFullAccess"})
  if k=="thread/fork":
   r["thread"]["forkedFromId"]=p["threadId"] if not p["threadId"].endswith("44") else tid
 elif k=="turn/start":
  if p["input"][-1]["text"]=="recording":
   assert p["input"][0]==dict(type="localAudio",path=os.path.join(os.getcwd(),"sound.wav"))
  else:assert not any(part["type"]=="localAudio" for part in p["input"])
  emit(id=m["id"],result=dict(turn={"id":"t"}))
  if p["input"][-1]["text"]=="auth":
   with open("attempt","a") as f:f.write("T")
   event("turn/completed",turn=dict(status="failed",id="t",error=dict(codexErrorInfo="unauthorized")))
   continue
  event("item/started",item=dict(type="contextCompaction"))
  event("item/completed",item=dict(type="contextCompaction"))
  event("item/agentMessage/delta",delta="not final")
  event("item/completed",item=dict(type="agentMessage",phase="commentary",text="not final"))
  event("item/agentMessage/delta",delta="answer")
  if p["input"][-1]["text"]=="ok":assert p["effort"]=="high"
  if p["input"][-1]["text"]=="hang":continue
  if p["input"][-1]["text"]=="reroute":
   event("model/rerouted",toModel="gpt-other")
   event("thread/tokenUsage/updated",tokenUsage=dict(modelContextWindow=333333))
  emit(method="model/rerouted",params=dict(threadId=tid,turnId="old",toModel="gpt-wrong"))
  if p["input"][-1]["text"] in ("ok","recording","reroute"):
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
	if cfg.DisplayNames["gpt-fixture"] != "GPT-Fixture" || cfg.DisplayNames["gpt-second"] != "" || strings.Join(cfg.Models, ",") != "gpt-fixture,gpt-second" || strings.Join(cfg.Efforts["gpt-second"], ",") != "low" {
		t.Fatal("paged list", cfg.Models)
	}
	var id string
	s := &Stream{Config: cfg, Effort: "high", Prompt: "test", Model: cfg.Default, Bind: func(v string) error { id = v; return nil }}
	if !cfg.AudioModels["gpt-fixture"] || cfg.AudioModels["gpt-second"] {
		t.Fatal("audio modalities", cfg.AudioModels)
	}
	for _, in := range []string{"ok", "recording", "reroute", "ok"} {
		want := "gpt-fixture"
		if in == "reroute" {
			want = "gpt-other"
		}
		var progress, completed []string
		observed := backend.WithTextComplete(ctx, func(text string) { completed = append(completed, text) })
		if in == "recording" {
			observed = backend.WithRecording(observed, filepath.Join(dir, "sound.wav"))
		}
		r, err := s.Send(observed, in, func(s string) { progress = append(progress, s) })
		if in == "reroute" && r.ContextWindow != 333333 || in != "reroute" && r.ContextWindow != 258048 {
			t.Fatalf("wrong effective window on %s: %d, %v", in, r.ContextWindow, err)
		}
		if !r.Compacted || strings.Join(progress, "") != backend.CompactStart+backend.CompactEnd+"not finalanswer" || strings.Join(completed, "|") != "not final|answer" {
			t.Fatal("invalid compaction progress", progress, err)
		}
		if err != nil || r.Text != "answer" || id == "" || r.Model != want {
			t.Fatal("failure", r.Model, err)
		}
	}
	if _, e = s.Send(ctx, "no final", nil); e == nil {
		t.Fatal("commentary accepted")
	}
	for _, want := range []string{"codex_refreshed", "codex_auth"} {
		_, err := s.Send(ctx, "auth", nil)
		if f, ok := err.(*backend.Failure); !ok || f.Code != want {
			t.Fatal("auth", err)
		}
	}
	for file, want := range map[string]string{"refresh": "R", "attempt": "TT"} {
		got, _ := os.ReadFile(filepath.Join(dir, file))
		if string(got) != want {
			t.Fatal(file, string(got))
		}
	}
	s.Close()
	for _, expect := range []string{"22", "33", "44"} {
		bound := 0
		fork := &Stream{Config: cfg, Prompt: "test", Model: cfg.Default, Effort: "high",
			Prefix: func(key string) (string, string) {
				if key != s.prefixKey {
					t.Fatal("unstable settings digest")
				}
				return strings.Replace(id, "11", expect, 1), strings.Replace(id, "11", "77", 1)
			},
			Bind: func(child string) error { bound++; return nil },
		}
		_, err := fork.Send(ctx, "ok", nil)
		fork.Close()
		if expect == "44" {
			if err == nil || bound != 0 {
				t.Fatal("unverified fork accepted")
			}
		} else if err != nil || bound != 1 || fork.forked != (expect == "22") {
			t.Fatal("incorrect fork or fallback", expect, err, bound)
		}
	}
	s = &Stream{Config: cfg, Prompt: "test", Model: cfg.Default, Thread: strings.Replace(id, "11", "22", 1)}
	if err := os.WriteFile(filepath.Join(dir, "override"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, e = s.Send(ctx, "ok", nil); e != backend.ErrAccount {
		t.Fatal("wrong thread accepted", e)
	}
	s.Close()
	s = &Stream{Config: cfg, Prompt: "test", Model: cfg.Default, Thread: id, Effort: "high"}
	if r, err := s.Send(ctx, "ok", nil); err != nil || r.Text != "answer" {
		t.Fatal("resumed thread", r, err)
	}
	sub, stop := context.WithCancel(ctx)
	defer stop()
	if _, e = s.Send(sub, "hang", func(piece string) {
		if piece == "answer" {
			stop()
		}
	}); e == nil || ctx.Err() != nil {
		t.Fatal("interrupt failed")
	}
	s.Close()
}

func TestModelWindow(t *testing.T) {
	for _, tt := range []struct{ base, max, percent, override, want int64 }{
		{272000, 872000, 95, 0, 206438},
		{500000, 872000, 95, 0, 206438},
		{272000, 872000, 95, 1000000, 206438},
		{272000, 872000, 95, 128000, 97280},
		{128000, 0, 100, 0, 102400},
		{0, 0, 0, 0, 0},
		{272000, 0, 120, 0, 0},
	} {
		w := modelWindow{Default: tt.base, Maximum: tt.max, Effective: tt.percent}
		if got := compactLimit(w.usable(tt.override)); got != tt.want {
			t.Errorf("%+v got %d", tt, got)
		}
	}
}
