package claude

import "testing"

func TestTestBotTools(t *testing.T) {
	if !validTools(true, []string{"Read", "TodoWrite"}) || !validTools(false, nil) {
		t.Fatal("valid tool set blocked")
	}
	for _, v := range [][]string{nil, {"Read", "TodoWrite", "Bash"}, {"Read", "Read"}, {"Read", "TodoWrite", "Write"}, {"Read", "TodoWrite", "mcp__x"}} {
		if validTools(true, v) {
			t.Fatal("unexpected tool granted")
		}
	}
	if validTools(false, []string{"Read"}) {
		t.Fatal("group tool granted")
	}
}
