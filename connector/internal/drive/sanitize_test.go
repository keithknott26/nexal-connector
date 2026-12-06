package drive

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

// The coordinator's error text is printed to the owner's terminal, so nothing
// that a terminal treats as a control function may survive: C0, DEL, and the C1
// range, where U+009B is a single-rune CSI.
func TestSanitizeStripsC0DelAndC1Controls(t *testing.T) {
	in := "over\x1b[31m quota\u009b2J\u0085\x7f\x00 now\r\n"
	got := sanitize(in, 400)
	if want := "over[31m quota2J now"; got != want {
		t.Fatalf("sanitize = %q, want %q", got, want)
	}
	// Printable non-ASCII text is not a control character and must be kept.
	if got := sanitize("quota dépassé — 25 MiB", 400); got != "quota dépassé — 25 MiB" {
		t.Fatalf("sanitize dropped printable text: %q", got)
	}
}

// The bound is a byte bound. A multi-byte rune that would cross it is dropped
// whole rather than written past the limit or cut in half.
func TestSanitizeNeverExceedsLimitOrSplitsARune(t *testing.T) {
	for limit := 0; limit <= 12; limit++ {
		got := sanitize("ab€€€€", limit)
		if len(got) > limit {
			t.Fatalf("limit %d: got %d bytes (%q)", limit, len(got), got)
		}
		if !utf8.ValidString(got) {
			t.Fatalf("limit %d: invalid UTF-8 %q", limit, got)
		}
	}
	if got := sanitize("ab€€", 4); got != "ab" {
		t.Fatalf("sanitize = %q, want the rune that crosses the limit dropped", got)
	}
	if got := sanitize(strings.Repeat("x", 500), 400); len(got) != 400 {
		t.Fatalf("ASCII bound: got %d bytes, want 400", len(got))
	}
}

// End to end: a C1 CSI in a coordinator error body does not reach the error
// text a caller prints.
func TestStatusErrorDropsC1EscapeFromCoordinatorBody(t *testing.T) {
	rec := httptest.NewRecorder()
	rec.WriteHeader(http.StatusForbidden)
	_, _ = rec.WriteString(`{"error":{"code":"quota\u009b_exceeded","message":"over\u009b2J quota"}}`)
	err := statusError(rec.Result())
	se, ok := err.(*StatusError)
	if !ok {
		t.Fatalf("statusError returned %T", err)
	}
	if se.Code != "quota_exceeded" || se.Message != "over2J quota" {
		t.Fatalf("code %q message %q still carry a control character", se.Code, se.Message)
	}
}
