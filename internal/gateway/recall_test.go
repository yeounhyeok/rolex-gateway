package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"rolex/internal/backend/claude"
	"rolex/internal/continuity"
	"rolex/internal/session"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"testing"
	"time"
)

// Exactly two initial turns, then two recalls on new processes with no answer in
// the follow-up. No Telegram client, real chat metadata, memory or shell tools.
func checkColdPair(t *testing.T, root, bin, model string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	dir := filepath.Join(t.TempDir(), "state")
	var markers, ids [2]string
	var seats [2]claude.Identity
	var recorded [4]store.NativeUsage
	for i := range markers {
		var b [8]byte
		_, e := rand.Read(b[:])
		must(t, e)
		markers[i] = hex.EncodeToString(b[:])
	}
	if markers[0] == markers[1] {
		t.Fatal("random collision")
	}
	in, e := policy().Admit(update(1, "check"))
	must(t, e)
	profile := continuity.Profile{Owner: telegram.Scope{Bot: policy().Bot, Kind: "dm", Chat: 42, Sender: 42}, Groups: map[telegram.Scope]string{in.Scope: "Follow the requested exact text format. No tools."}}
	for phase := 0; phase < 2; phase++ {
		func() {
			pair, _, err := claude.PairStatus(ctx, root, bin)
			must(t, err)
			if phase == 0 {
				seats = pair.IDs
			} else if seats != pair.IDs {
				t.Fatal("seat changed")
			}
			db, err := store.Open(dir)
			must(t, err)
			defer db.Close()
			g, err := NewDual(db, policy, profile, pair, model, nil)
			must(t, err)
			defer g.Close()
			original := g.open
			for lane := 0; lane < 2; lane++ {
				idx := 2*phase + lane
				seq := int64(idx + 1)
				text := "Remember this test label for this session: " + markers[lane] + ". Reply exactly OK."
				want := "OK"
				prefix := ""
				job := int64(0)
				if phase == 1 {
					text = "Reply with only the exact test label from my previous message. No punctuation."
					want = markers[lane]
				}
				if lane == 1 {
					job = 2
					prefix = "/job "
					if phase == 1 {
						prefix = "/continue #2 "
					}
				}
				opened := false
				g.open = func(turn store.Turn) (session.Stream, error) {
					if opened || turn.Seq != seq || turn.Job != job || turn.Text != text || turn.Resume != (phase == 1) || turn.Slot != seats[lane].Name || turn.IdentityHash != seats[lane].Fingerprint || turn.Native == "" || turn.Scope != in.Scope {
						t.Fatal("routing mismatch", seq)
					}
					if phase == 0 {
						ids[lane] = turn.Native
					} else if ids[lane] != turn.Native || strings.Contains(turn.Text, markers[0]) || strings.Contains(turn.Text, markers[1]) {
						t.Fatal("invalid recall input")
					}
					if ids[0] == ids[1] {
						t.Fatal("session collision")
					}
					opened = true
					return original(turn)
				}
				a := input(t, g, update(seq, prefix+text))
				if a.Job != job || a.Seq != seq {
					t.Fatal("wrong claim", seq)
				}
				start := time.Now()
				turnCtx, stop := context.WithTimeout(ctx, 32*time.Second)
				err = g.Work(turnCtx)
				stop()
				if err != nil || !opened {
					t.Fatal("unconfirmed turn; no retry", seq)
				}
				d := deliver(t, g, 200+seq)
				body := d.Body
				if lane == 1 {
					var found bool
					body, found = strings.CutPrefix(body, "#2 done · ")
					if !found {
						t.Fatal("job delivery", seq)
					}
				}
				if d.Scope != in.Scope || d.Job != job || d.Seq != seq || strings.TrimSpace(body) != want {
					t.Fatal("reply mismatch", seq)
				}
				v, e := db.UsageFor(in.Scope, seq, seats[lane].Name)
				if e != nil {
					t.Fatal("usage missing", seq)
				}
				recorded[idx] = v
				other := in.Scope
				other.Thread++
				if _, e = db.UsageFor(other, seq, seats[lane].Name); e == nil {
					t.Fatal("wrong scope")
				}
				if _, e = db.UsageFor(in.Scope, seq, seats[1-lane].Name); e == nil {
					t.Fatal("wrong seat")
				}
				t.Logf("turn=%d slot=%d resumed=%t exact=true input=%d read=%d write=%d output=%d ms=%d", seq, lane+1, phase == 1, v.Input, v.Read, v.Write, v.Output, time.Since(start).Milliseconds())
			}
		}()
	}
	db, e := store.Open(dir)
	must(t, e)
	defer db.Close()
	for i, want := range recorded {
		v, e := db.UsageFor(in.Scope, int64(i+1), seats[i%2].Name)
		if e != nil || v != want {
			t.Fatal("report persistence", i)
		}
	}
	fmt.Fprintln(os.Stdout, "two isolated cold recalls, four usage rows verified")
}
func TestColdPairOffline(t *testing.T) {
	root := filepath.Join(t.TempDir(), "fixture")
	bin := filepath.Join(t.TempDir(), "fixture-cli")
	for _, n := range []string{claude.First, claude.Second} {
		_, e := claude.Native(root, bin, n, true)
		must(t, e)
	}
	must(t, os.WriteFile(bin, []byte(`#!/usr/bin/python3
import os,json,sys
if sys.argv[1]=='auth':
 print(json.dumps(dict(loggedIn=True,authMethod='claude.ai',apiProvider='firstParty',orgId=os.path.basename(os.environ['HOME']),email='fixture@example.invalid',configDirectory=os.environ['CLAUDE_CONFIG_DIR'])))
 sys.exit(0)
assert sys.argv[-3]=='offline' and sys.argv[sys.argv.index('--tools')+1]=='' and '--strict-mcp-config' in sys.argv
sid=sys.argv[-1]
msg=json.loads(sys.stdin.readline()); assert msg['session_id']==sid
if sys.argv[-2]=='--session-id':
 with open(sid,'x') as f:f.write(msg['message']['content'].split(': ')[1].split('.')[0])
 reply='OK'
else:
 assert sys.argv[-2]=='--resume'
 with open(sid) as f:reply=f.read()
print(json.dumps(dict(type='result',subtype='success',is_error=False,result=reply,session_id=sid,usage=dict(input_tokens=1,output_tokens=2,cache_read_input_tokens=0,cache_creation_input_tokens=3))),flush=True)
`), 0700))
	checkColdPair(t, root, bin, "offline")
}
