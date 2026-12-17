package claude

import (
	"context"
	guuid "github.com/google/uuid"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExplicitNativeCheck(t *testing.T) {
	if os.Getenv("ROLEX_NATIVE_CHECK") != "yes" {
		t.SkipNow()
	}
	home, _ := os.UserHomeDir()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	pair, good, e := PairStatus(ctx, filepath.Join(home, ".rolex"), filepath.Join(home, ".local/bin/claude"))
	if e != nil {
		t.Fatalf("profile: %v %v", good, e)
	}
	for i, id := range pair.IDs {
		key := guuid.NewString()
		for _, resume := range []bool{false, true} {
			c, e := pair.OpenAgent(ctx, id, "sonnet", "Reply with the requested word only. No tools.", key, resume, i == 0)
			if e != nil {
				t.Fatal(e)
			}
			text := "Remember the word marigold and reply marigold."
			if resume {
				text = "What word did I ask you to remember?"
			}
			r, e := c.Send(ctx, text, nil)
			c.Close()
			if e != nil || !strings.Contains(strings.ToLower(r.Text), "marigold") {
				t.Errorf("slot %d resume %v init %v err %v", i, resume, c.initialized, e)
				break
			}
			t.Logf("slot %d resume %v confirmed", i, resume)
		}
	}
}
