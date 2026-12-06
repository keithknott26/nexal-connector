package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestReadTailReturnsOnlyTrailingBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "console.log")
	if err := os.WriteFile(path, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		max  int64
		want string
	}{
		{4, "6789"},
		{10, "0123456789"},
		{100, "0123456789"},
	} {
		got, err := readTail(path, c.max)
		if err != nil || got != c.want {
			t.Fatalf("readTail(max=%d) = %q, %v; want %q", c.max, got, err, c.want)
		}
	}
}

func TestReadTailMissingFileErrors(t *testing.T) {
	if _, err := readTail(filepath.Join(t.TempDir(), "absent.log"), 8); err == nil {
		t.Fatal("readTail of a missing file returned no error")
	}
}

func TestConsoleSnippet(t *testing.T) {
	if got := consoleSnippet(""); got != "<none>" {
		t.Fatalf("empty console = %q, want <none>", got)
	}
	if got := consoleSnippet("\n  \n\n"); got != "<none>" {
		t.Fatalf("blank-only console = %q, want <none>", got)
	}
	var lines []string
	for i := 1; i <= 10; i++ {
		lines = append(lines, fmt.Sprintf("  line%d  ", i), "")
	}
	got := consoleSnippet(strings.Join(lines, "\n"))
	if want := "line3 | line4 | line5 | line6 | line7 | line8 | line9 | line10"; got != want {
		t.Fatalf("snippet keeps last 8 non-blank trimmed lines: got %q, want %q", got, want)
	}
	long := consoleSnippet(strings.Repeat("x", 5000))
	if len(long) != 2003 || !strings.HasPrefix(long, "...") || strings.Trim(long[3:], "x") != "" {
		t.Fatalf("long snippet not truncated to a 2000-byte tail: len=%d", len(long))
	}
}

// The 2000-byte tail cut is a byte cut; when it lands inside a multi-byte
// character the leading fragment must be dropped, not passed on as invalid
// UTF-8 in the boot error.
func TestConsoleSnippetKeepsValidUTF8WhenCutSplitsRune(t *testing.T) {
	// 2000 bytes of two-byte runes plus one ASCII byte: the 2000-byte tail
	// starts on the continuation byte of the first "é".
	got := consoleSnippet(strings.Repeat("é", 1000) + "x")
	if !utf8.ValidString(got) {
		t.Fatalf("snippet is not valid UTF-8, starts %q", got[:6])
	}
	if want := "..." + strings.Repeat("é", 999) + "x"; got != want {
		t.Fatalf("snippet = %d bytes starting %q, want the 999 whole runes of the tail", len(got), got[:7])
	}
}
