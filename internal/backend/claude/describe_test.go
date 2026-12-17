package claude

import "testing"

func TestDescribeAndAgentTools(t *testing.T) {
	if got := describe("Bash", map[string]any{"command": "systemctl   --user\n is-active x", "description": "d"}); got != "🔧 도구 실행" {
		t.Fatal(got)
	}
	if !validAgentTools([]string{"Edit", "Read"}) || validAgentTools([]string{"Bash", "Bash"}) || validAgentTools([]string{"mcp__x"}) || validAgentTools(nil) {
		t.Fatal("agent tool validation")
	}
}
