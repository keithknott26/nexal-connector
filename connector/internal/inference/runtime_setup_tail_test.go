package inference

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTailTrimsAndKeepsValidUTF8(t *testing.T) {
	if got := tail([]byte("  boom \n")); got != "boom" {
		t.Fatalf("tail short = %q", got)
	}
	// 3-byte runes followed by one ASCII byte so the 600-byte cut lands mid-rune.
	in := strings.Repeat("€", 400) + "x"
	got := tail([]byte(in))
	if !utf8.ValidString(got) {
		t.Fatalf("tail produced invalid UTF-8: %q", got)
	}
	if !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "x") {
		t.Fatalf("tail = %q", got)
	}
}
