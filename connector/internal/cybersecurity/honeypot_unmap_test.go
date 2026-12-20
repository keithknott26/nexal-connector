package cybersecurity

import (
	"net/netip"
	"strings"
	"testing"
	"time"
)

// An IPv4-mapped IPv6 source is the same computer as its IPv4 form: it must get
// the same evidence tag and share a limiter cool-off key.
func TestHoneypotTreatsMappedIPv4AsSameSource(t *testing.T) {
	now := time.Now()
	v4 := netip.MustParseAddr("192.168.1.7")
	mapped := netip.MustParseAddr("::ffff:192.168.1.7")
	a, err := honeypotEvent(honeypotHit{at: now, service: "ssh", port: 2222, source: v4})
	if err != nil {
		t.Fatal(err)
	}
	b, err := honeypotEvent(honeypotHit{at: now, service: "ssh", port: 2222, source: mapped})
	if err != nil {
		t.Fatal(err)
	}
	if a.EvidenceRef != b.EvidenceRef || !strings.HasPrefix(a.EvidenceRef, "honeypot_ssh_lan_") {
		t.Fatalf("evidence refs differ for one source: %q vs %q", a.EvidenceRef, b.EvidenceRef)
	}
	if a.EventID == b.EventID {
		t.Fatal("each event must have its own id")
	}

	var l honeypotLimiter
	if !l.allow(honeypotHit{at: now, service: "ssh", port: 2222, source: v4}) {
		t.Fatal("first hit must be allowed")
	}
	if l.allow(honeypotHit{at: now.Add(time.Second), service: "ssh", port: 2222, source: mapped}) {
		t.Fatal("mapped form of the same source must be inside the cool-off")
	}
}
