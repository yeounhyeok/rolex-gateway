package codex

import (
	"crypto/sha256"
	"strings"
	"testing"
)

func TestVerifiedRetainedInputs(t *testing.T) {
	msg := func(role, body string) string {
		return `{"type":"message","role":"` + role + `","content":[{"type":"input_text","text":"` + body + `"}]}`
	}
	data := strings.Join([]string{
		`{"type":"event_msg","payload":{"type":"task_started","turn_id":"wanted"}}`,
		`{"type":"compacted","payload":{"replacement_history":[` + msg("user", "discard") + `]}}`,
		`{"type":"compacted","payload":{"replacement_history":[` + msg("user", "keep") + "," + msg("assistant", "fake") + `]}}`,
		`{"type":"response_item","payload":` + msg("user", "fresh") + `}`,
		`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"wanted"}}`,
	}, "\n")
	got := retainedInputs([]byte(data), "wanted")
	if len(got) != 2 || !got[sha256.Sum256([]byte("keep"))] || !got[sha256.Sum256([]byte("fresh"))] {
		t.Fatal("wrong inputs", len(got))
	}
	for _, bad := range []string{data[20:], strings.Replace(data, "wanted", "other", 1), strings.Replace(data, "task_complete", "not_complete", 1), strings.ReplaceAll(data, "compacted", "ignored")} {
		if len(retainedInputs([]byte(bad), "wanted")) != 0 {
			t.Fatal("unverified input proof")
		}
	}
}
