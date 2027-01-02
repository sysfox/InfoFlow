package pageext

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateUTF8Bytes(t *testing.T) {
	s := strings.Repeat("你", 10)
	for max := 0; max <= len(s); max++ {
		got := truncateUTF8Bytes(s, max)
		if len(got) > max || !utf8.ValidString(got) {
			t.Fatalf("max=%d got %q", max, got)
		}
	}
	if got := truncateUTF8Bytes("abc", 10); got != "abc" {
		t.Fatalf("got %q", got)
	}
}
