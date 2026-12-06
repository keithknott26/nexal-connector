package remoteinference

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// clean bounds its result in bytes, so the cut can land inside a multi-byte
// character. The result must stay valid UTF-8 and within the bound.
func TestCleanKeepsValidUTF8WhenBoundSplitsRune(t *testing.T) {
	in := strings.Repeat("a", 9) + "é" + "tail" // "é" occupies bytes 9-10
	got := clean(in, 10)
	if !utf8.ValidString(got) {
		t.Fatalf("clean returned invalid UTF-8: %q", got)
	}
	if want := strings.Repeat("a", 9); got != want {
		t.Fatalf("clean = %q, want %q", got, want)
	}
	// A cut on a rune boundary keeps the whole character.
	if got, want := clean(in, 11), strings.Repeat("a", 9)+"é"; got != want {
		t.Fatalf("clean = %q, want %q", got, want)
	}
	// Short text and control characters behave as before.
	if got := clean("a\tb\nc", 280); got != "a b c" {
		t.Fatalf("clean = %q, want %q", got, "a b c")
	}
	if got := clean(" \n ", 280); got != "failed" {
		t.Fatalf("clean = %q, want %q", got, "failed")
	}
}

func TestCleanReplacesC1Controls(t *testing.T) {
	if got := clean("a\u0085b\u009bc\u007fd", 280); got != "a b c d" {
		t.Fatalf("clean = %q", got)
	}
}
