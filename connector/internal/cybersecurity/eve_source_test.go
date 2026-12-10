package cybersecurity

import (
	"strings"
	"testing"
	"time"
)

// ValidateEVESource is the pre-flight check nexal-security-normalize runs before
// reading a capture. Its bounds must be exactly the ones Event.Validate later
// puts on the fields these values become, or a source accepted here could still
// fail every alert (too loose) or a valid one could be refused (too tight).
func TestValidateEVESourceBounds(t *testing.T) {
	for _, tc := range []struct {
		name, source, rules string
		ok                  bool
	}{
		{"plain", "capture_1", "public_1", true},
		{"longest source", strings.Repeat("a", 80), "r", true},
		{"longest rules", "c", strings.Repeat("r", 40), true},
		{"source too long", strings.Repeat("a", 81), "r", false},
		{"rules too long", "c", strings.Repeat("r", 41), false},
		{"empty source", "", "r", false},
		{"empty rules", "c", "", false},
		// The source must be an opaque capture UUID, never a path: a path would
		// leak a directory layout into the event ID's digest source.
		{"path source", "/var/log/suricata/eve.json", "r", false},
		{"relative path source", "../eve", "r", false},
		{"trailing newline", "capture\n", "r", false},
		{"space in rules", "c", "rules 1", false},
		{"non-ascii source", "captüre", "r", false},
	} {
		err := ValidateEVESource(tc.source, tc.rules)
		if (err == nil) != tc.ok {
			t.Errorf("%s: ValidateEVESource(%q, %q) = %v, want ok=%v", tc.name, tc.source, tc.rules, err, tc.ok)
		}
	}
}

// A bad invocation must be refused on every line, not only at the first alert:
// a quiet capture (flows only) would otherwise run to completion with a source
// that could never have labelled an event.
func TestNormalizeEVERefusesBadSourceEvenForNonAlerts(t *testing.T) {
	flow := []byte(`{"event_type":"flow"}`)
	now := time.Now()
	for _, tc := range []struct {
		name, source, rules string
		offset              uint64
	}{
		{"path source", "/tmp/eve.json", "public_1", 1},
		{"oversized rules", "capture", strings.Repeat("r", 41), 1},
		{"zero offset", "capture", "public_1", 0},
	} {
		e, err := NormalizeEVE(flow, tc.source, tc.offset, tc.rules, now)
		if err == nil || e != nil {
			t.Errorf("%s: NormalizeEVE = (%v, %v), want a refusal", tc.name, e, err)
		}
	}
}

// The longest accepted source and ruleset version must still produce an alert
// that passes Event.Validate, proving the two sets of bounds agree.
func TestNormalizeEVEAcceptsBoundaryLengths(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	line := []byte(`{"event_type":"alert","timestamp":"2026-09-25T12:00:00.000000+0000","alert":{"signature_id":7,"severity":2}}`)
	rules := strings.Repeat("r", 40)
	e, err := NormalizeEVE(line, strings.Repeat("a", 80), 1, rules, now)
	if err != nil {
		t.Fatalf("NormalizeEVE at boundary lengths: %v", err)
	}
	if e.DetectorVersion != rules || e.Severity != "medium" {
		t.Fatalf("event = %+v", e)
	}
	if err := e.Validate(now); err != nil {
		t.Fatalf("boundary event fails its own validation: %v", err)
	}
}
