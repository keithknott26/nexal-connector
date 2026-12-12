package config

import (
	"strings"
	"testing"
)

// An invalid entry is refused by AddStaticPeer itself, before the merged list
// is built, and the caller's slice is never modified on either path.
func TestAddStaticPeerRefusesInvalidEntryAndKeepsInput(t *testing.T) {
	a := StaticPeer{Endpoint: "https://10.20.0.5:8443", Fingerprint: fpA}
	list := []StaticPeer{a}
	for _, bad := range []StaticPeer{
		{Endpoint: "https://203.0.113.9:8443", Fingerprint: fpB},
		{Endpoint: "https://10.30.0.5:8443", Fingerprint: "not-a-fingerprint"},
	} {
		if out, err := AddStaticPeer(list, bad); err == nil || out != nil {
			t.Fatalf("AddStaticPeer(%+v) = %+v, %v; want nil, error", bad, out, err)
		}
	}
	// A successful add sorts a copy; the caller's backing array is untouched.
	in := []StaticPeer{{Endpoint: "https://10.30.0.5:8443", Fingerprint: fpB}}
	out, err := AddStaticPeer(in, a)
	if err != nil || len(out) != 2 || out[0].Fingerprint != fpA {
		t.Fatalf("out = %+v err = %v", out, err)
	}
	if len(in) != 1 || in[0].Fingerprint != fpB {
		t.Fatalf("input mutated: %+v", in)
	}
}

// RemoveStaticPeer validates the fingerprint shape before searching, so a
// malformed value gets the format error rather than "not configured".
func TestRemoveStaticPeerRejectsMalformedFingerprint(t *testing.T) {
	list := []StaticPeer{{Endpoint: "https://10.20.0.5:8443", Fingerprint: fpA}}
	for _, fp := range []string{"", strings.ToUpper(fpA), fpA[:63], fpA + "0", "zz" + fpA[2:]} {
		out, err := RemoveStaticPeer(list, fp)
		if err == nil || out != nil || !strings.Contains(err.Error(), "64 lowercase hex") {
			t.Fatalf("RemoveStaticPeer(%q) = %+v, %v; want format error", fp, out, err)
		}
	}
	if len(list) != 1 || list[0].Fingerprint != fpA {
		t.Fatalf("input mutated: %+v", list)
	}
}

// Both endpoint and fingerprint are required keys; a payload carrying only one
// of them is unusable and must be refused, while omitting label is fine.
func TestDecodeStaticPeerRequiresEndpointAndFingerprint(t *testing.T) {
	for _, body := range []string{
		`{}`,
		`{"endpoint":"https://10.20.0.5:8443"}`,
		`{"fingerprint":"` + fpA + `"}`,
		`{"fingerprint":"` + fpA + `","label":"studio"}`,
	} {
		if _, err := DecodeStaticPeer([]byte(body)); err == nil {
			t.Fatalf("DecodeStaticPeer(%s) accepted a payload missing a required key", body)
		}
	}
	p, err := DecodeStaticPeer([]byte(`{"endpoint":"https://10.20.0.5:8443","fingerprint":"` + fpA + `"}`))
	if err != nil || p.Label != "" || p.Fingerprint != fpA {
		t.Fatalf("label-less payload: %+v, %v", p, err)
	}
}
