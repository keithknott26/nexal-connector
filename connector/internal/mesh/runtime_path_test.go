package mesh

import (
	"testing"
	"time"
)

// Idle peers keep the test off the service prober while still exercising the
// path classification, which does not depend on lifecycle.
func TestTranslateRuntimeClassifiesNATAndRelayedPathsAndStripsSelfPrefix(t *testing.T) {
	now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
	out := []byte(`{"management":{"connected":true},"netbirdIp":"100.86.1.2/16","peers":{"details":[
		{"fqdn":"studio.peers.mesh.nexal.systems","netbirdIp":"100.86.1.3/32","publicKey":"path-nat","status":"Idle",
		 "connectionType":"P2P","iceCandidateType":{"local":"host","remote":"srflx"},
		 "iceCandidateEndpoint":{"remote":"203.0.113.9:51820"}},
		{"fqdn":"mini.peers.mesh.nexal.systems","netbirdIp":"100.86.1.4/32","publicKey":"path-relay","status":"Idle",
		 "connectionType":"Relayed","iceCandidateEndpoint":{"remote":"192.168.1.7:51820"}}]}}`)
	s := translateRuntime(out, now)
	if s.SelfTunnelAddress != "100.86.1.2" {
		t.Errorf("SelfTunnelAddress = %q; want prefix stripped", s.SelfTunnelAddress)
	}
	if len(s.Peers) != 2 {
		t.Fatalf("peers = %+v; want 2", s.Peers)
	}
	nat := s.Peers[0]
	if nat.Path != PathDirect || nat.PathLabel != "P2P — direct" || nat.DirectVia != "nat" ||
		nat.DirectAddress != "203.0.113.9" || nat.DirectIsPrivate || nat.TunnelAddress != "100.86.1.3" {
		t.Errorf("NAT-traversed peer = %+v", nat)
	}
	relay := s.Peers[1]
	if relay.Path != PathRelay || relay.PathLabel != "neXal Relay — metered" {
		t.Errorf("relayed peer path = %q (%q); want relay", relay.Path, relay.PathLabel)
	}
	// A relayed link has no direct endpoint, even if the runtime reports one.
	if relay.DirectAddress != "" || relay.DirectVia != "" || relay.DirectIsPrivate {
		t.Errorf("relayed peer carries direct fields: %+v", relay)
	}
}
