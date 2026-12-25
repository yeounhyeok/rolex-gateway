package agy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"rolex/internal/backend"
)

const fakeACP = `#!/usr/bin/python3
import sys,json,os,base64
assert sys.argv[1:]==["acp","--dangerously-skip-permissions"]
sid="00000000-0000-0000-0000-000000000001"
mode=open("mode").read()
def update(kind,text,session=sid):
 print(json.dumps(dict(method="session/update",params=dict(sessionId=session,update=dict(sessionUpdate=kind,content=dict(type="text",text=text))))),flush=True)
for line in sys.stdin:
 v=json.loads(line)
 k,p=v['method'],v['params']
 if k=="initialize":
  r=dict(agentCapabilities=dict(loadSession=True,promptCapabilities=dict(audio=mode!="unsupported",image=True)))
 elif k in ("session/load","session/new"):
  if k=="session/load":
   assert p["sessionId"]==sid
   update("agent_message_chunk","old")
  r=dict(sessionId=sid if mode!="mismatch" else sid.replace("1","2"),models=dict(availableModels=[dict(modelId="gemini-test"),dict(modelId="claude-test")]))
 elif k=="session/set_model":
  assert p["sessionId"]==sid and p["modelId"] in ("gemini-test","claude-test")
  r={}
 elif k=="session/prompt":
  assert p["sessionId"]==sid
  a,b=p["prompt"]
  assert a["type"]=="text" and base64.b64decode(b["data"])==b"fixture"
  with open("calls","a") as f:f.write(b["type"]+" "+b["mimeType"]+"\n")
  if mode=="lost":sys.exit()
  update("agent_message_chunk","wrong","another")
  update("agent_thought_chunk","not for display")
  update("agent_message_chunk","one ")
  update("agent_message_chunk","two")
  r=dict(stopReason="end_turn",usage=dict(inputTokens=330,outputTokens=7,cachedReadTokens=20))
 else:raise ValueError(k)
 print(json.dumps(dict(id=v["id"],result=r)),flush=True)
`

func TestRecordingACP(t *testing.T) {
	for _, mode := range []string{"ok", "unsupported", "mismatch", "lost"} {
		t.Run(mode, func(t *testing.T) {
			cfg := setup(t, mode)
			if err := os.WriteFile(cfg.Binary, []byte(fakeACP), 0700); err != nil {
				t.Fatal(err)
			}
			s := &Stream{Config: cfg, Model: "gemini-test", Prompt: "guide"}
			defer s.Close()
			if mode == "mismatch" {
				s.Conversation = "00000000-0000-0000-0000-000000000001"
			}
			var binds []string
			s.Bind = func(id, h string) error { binds = append(binds, id); return nil }
			for _, file := range []string{"sound.wav", "sound.mp3", "voice.png"} {
				path := filepath.Join(cfg.Home, file)
				if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
					t.Fatal(err)
				}
				if file == "voice.png" {
					s.Model = "claude-test"
				}
				var chunks strings.Builder
				ctx := backend.WithRecording(context.Background(), path)
				r, err := s.Send(ctx, "test", func(x string) { chunks.WriteString(x) })
				if mode != "ok" {
					if err == nil {
						t.Fatal("unexpected success")
					}
					break
				}
				if err != nil || r.Text != "one two" || chunks.String() != r.Text || len(r.Usage) == 0 || !idPattern.MatchString(s.Conversation) {
					t.Fatal(r, err)
				}
			}
			got, _ := os.ReadFile(filepath.Join(cfg.Home, "calls"))
			want := ""
			if mode == "ok" {
				want = "audio audio/wav\naudio audio/mpeg\nimage image/png\n"
				if len(binds) != 2 || binds[0] != binds[1] {
					t.Fatal(binds)
				}
			} else if mode == "lost" {
				want = "audio audio/wav\n"
			}
			if string(got) != want {
				t.Fatalf("unexpected prompts: %q", got)
			}
		})
	}
}
