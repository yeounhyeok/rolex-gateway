package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestModelHandshake(t *testing.T) {
	dir := t.TempDir()
	root, bin := filepath.Join(dir, "state"), filepath.Join(dir, "cli")
	script := `#!/usr/bin/python3
import json,os,sys
h=os.environ['HOME']
assert not os.getenv("ANTHROPIC_API_KEY")
if sys.argv[1:]==["auth","status","--json"]:
 org=os.path.basename(h)
 print(json.dumps(dict(loggedIn=True,authMethod="claude.ai",apiProvider="firstParty",orgId=org,email=org+"@example.invalid",configDirectory=h+"/.claude")))
else:
 assert sys.argv[1]=="-p" and "--no-session-persistence" in sys.argv
 assert sys.argv[sys.argv.index("--tools")+1]==""
 assert "--strict-mcp-config" in sys.argv and "--disable-slash-commands" in sys.argv
 msg=json.loads(sys.stdin.read())
 assert msg==dict(type="control_request",request_id="rolex-models",request=dict(subtype="initialize"))
 print(json.dumps(dict(type="control_response",response=dict(request_id="rolex-models",subtype="success",response=dict(models=[
   dict(value="default",resolvedModel="claude-opus-6-1"),
   dict(value="opus",resolvedModel="claude-opus-6-1",supportedEffortLevels=["low","high","unsupported","low"]),
   dict(value="claude-new-7",supportsEffort=False),
   dict(value="haiku",resolvedModel="claude-opus-6-1"),
   dict(value="claude-bad\nname"),dict(value="gpt-test"),dict(value="sonnet")])))))
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{First, Second} {
		if _, err := Native(root, bin, name, true); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("ANTHROPIC_API_KEY", "ignored")
	pair, _, e := PairStatus(context.Background(), root, bin)
	if e != nil {
		t.Fatal(e)
	}
	pair.IDs[1].Fingerprint = "changed"
	both := pair.Models(context.Background())
	c := both[0]
	if !slices.Equal(c.Models, []string{"claude-opus-6-1", "claude-new-7"}) || len(c.Aliases) != 1 || c.Aliases["opus"] != "claude-opus-6-1" || !slices.Equal(c.Efforts["claude-opus-6-1"], []string{"low", "high"}) || len(both[1].Models) != 0 {
		t.Fatal("wrong discovery result", both)
	}
	if _, ok := c.Efforts["claude-new-7"]; !ok {
		t.Fatal("missing explicit no effort")
	}
	bad := `{"type":"control_response","response":{"subtype":"success","request_id":"other","response":{"models":[{"value":"claude-not-ours"}]}}}`
	if len(decodeModels(strings.NewReader(bad)).Models) != 0 {
		t.Fatal("unexpected request accepted")
	}
}

func TestAPIModelPages(t *testing.T) {
	pages := 0
	ids, e := apiModels(func(path string, p *modelPage) error {
		pages++
		if pages == 1 {
			return json.Unmarshal([]byte(`{"data":[{"id":"claude-a-5"}],"has_more":true,"last_id":"claude-a-5"}`), p)
		}
		if path != "/v1/models?limit=100&after_id=claude-a-5" {
			t.Fatal(path)
		}
		return json.Unmarshal([]byte(`{"data":[{"id":"claude-a-5"},{"id":"claude-b-6"},{"id":"other"}]}`), p)
	})
	if e != nil || !slices.Equal(ids, []string{"claude-a-5", "claude-b-6"}) {
		t.Fatal(ids, e)
	}
	if ids, err := apiModels(func(_ string, p *modelPage) error { p.More = true; p.Last = "claude-loop"; return nil }); err == nil || len(ids) != 0 {
		t.Fatal("accepted loop")
	}
}
