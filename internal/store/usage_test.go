package store

import (
	"strings"
	"testing"
)

func TestExplicitCounters(t *testing.T) {
	const sample = `{"input_tokens":1,"output_tokens":4,"cache_read_input_tokens":0,"cache_creation_input_tokens":17,"other":{}}`
	if v, e := parseUsage(sample); e != nil || v != (NativeUsage{1, 0, 17, 4}) {
		t.Fatal(v, e)
	}
	for _, s := range []string{"null", "{}", `{"input_tokens":1}`, strings.Replace(sample, "17", "null", 1), strings.Replace(sample, "17", "-1", 1), strings.Replace(sample, "17", "1.7", 1), strings.Replace(sample, "17", "99999999999999999999999", 1)} {
		if _, e := parseUsage(s); e != ErrUnmetered {
			t.Fatal("bad counter")
		}
	}
}
