package config

import "testing"

// Two entries that dial one address and port are a duplicate however the second
// one is spelled: the transport reaches a single listener there, so a second
// fingerprint for it is the mistake the duplicate-endpoint rule exists to show.
func TestStaticPeerDuplicateEndpointIgnoresSpelling(t *testing.T) {
	for name, pair := range map[string][2]string{
		"trailing slash":    {"https://10.20.0.5:8443", "https://10.20.0.5:8443/"},
		"upper-case scheme": {"https://10.20.0.5:8443", "HTTPS://10.20.0.5:8443"},
		"zero-padded port":  {"https://10.20.0.5:8443", "https://10.20.0.5:08443"},
		"IPv6 spelling":     {"https://[fd00::1]:8443", "https://[FD00:0:0:0:0:0:0:1]:8443"},
		"IPv4-mapped IPv6":  {"https://10.20.0.5:8443", "https://[::ffff:10.20.0.5]:8443"},
	} {
		t.Run(name, func(t *testing.T) {
			first := StaticPeer{Endpoint: pair[0], Fingerprint: fpA}
			second := StaticPeer{Endpoint: pair[1], Fingerprint: fpB}
			for _, p := range []StaticPeer{first, second} {
				if err := p.Validate(); err != nil {
					t.Fatalf("%q is not a valid endpoint on its own: %v", p.Endpoint, err)
				}
			}
			if err := ValidateStaticPeers([]StaticPeer{first, second}); err == nil {
				t.Fatalf("%q and %q accepted as two endpoints", pair[0], pair[1])
			}
			if _, err := AddStaticPeer([]StaticPeer{first}, second); err == nil {
				t.Fatalf("%q added beside %q", pair[1], pair[0])
			}
		})
	}
}

// A different port or a different address is a different endpoint.
func TestStaticPeerDistinctEndpointsStillAccepted(t *testing.T) {
	list := []StaticPeer{
		{Endpoint: "https://10.20.0.5:8443", Fingerprint: fpA},
		{Endpoint: "https://10.20.0.5:8444", Fingerprint: fpB},
		{Endpoint: "https://10.20.0.6:8443", Fingerprint: "cc" + fpA[2:]},
	}
	if err := ValidateStaticPeers(list); err != nil {
		t.Fatalf("distinct endpoints refused: %v", err)
	}
}
