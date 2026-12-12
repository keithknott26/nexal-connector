package remoteinference

import (
	"strings"
	"testing"
)

// size feeds the "Downloading X: N% (a of b)" progress line, so its unit switch
// at exactly 1 GiB and its whole-MB truncation below that are user-visible.
func TestSizeSwitchesToGigabytesAtOneGiB(t *testing.T) {
	for _, tc := range []struct {
		in   int64
		want string
	}{
		{0, "0 MB"},
		{(1 << 20) - 1, "0 MB"},
		{1 << 20, "1 MB"},
		{(1 << 30) - 1, "1023 MB"},
		{1 << 30, "1.0 GB"},
		{3*(1<<30) + (1<<30)/2, "3.5 GB"},
	} {
		if got := size(tc.in); got != tc.want {
			t.Errorf("size(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// lineTail must keep only the newest 4096 bytes of a chatty server's output, so
// the failure message quotes the end of the log rather than the start.
func TestLineTailKeepsOnlyTheNewest4096Bytes(t *testing.T) {
	var tail lineTail
	if n, err := tail.Write([]byte(strings.Repeat("a", 4000))); n != 4000 || err != nil {
		t.Fatalf("Write = %d, %v", n, err)
	}
	// Crossing the cap in one write reports the full length written.
	if n, err := tail.Write([]byte(strings.Repeat("b", 200) + "\nend")); n != 204 || err != nil {
		t.Fatalf("Write = %d, %v", n, err)
	}
	got := tail.String()
	if len(got) != 4096 {
		t.Fatalf("len = %d, want 4096", len(got))
	}
	if !strings.HasSuffix(got, "\nend") || !strings.HasPrefix(got, "a") {
		t.Fatalf("tail kept the wrong end: prefix %q suffix %q", got[:8], got[len(got)-16:])
	}
	if a := strings.Count(got, "a"); a != 4096-204 {
		t.Fatalf("kept %d leading bytes from the first write, want %d", a, 4096-204)
	}
}
