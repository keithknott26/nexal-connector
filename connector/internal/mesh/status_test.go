package mesh

import (
	"strings"
	"testing"
	"time"
)

func TestUnavailableProviderFailsClosed(t *testing.T) {
	s := (UnavailableProvider{}).Snapshot()
	if s.ProviderAvailable || s.Lifecycle != LifecycleUnavailable || s.PQ != PQUnsupported || s.Peers == nil {
		t.Fatalf("unexpected unavailable status: %#v", s)
	}
	if s.Discovery.Gateway != "" || s.Discovery.Bridge != "" {
		t.Fatalf("unavailable provider fabricated discovery: %#v", s.Discovery)
	}
}

func TestSanitizeSnapshotRejectsUpstreamAndUnauthorizedSharing(t *testing.T) {
	s := Status{Peers: []Peer{{Hostname: HostnameStatus{State: "ready", Hostname: "device.netbird.cloud"},
		FileSharing:   FileSharing{Authorized: true, Available: true, Address: "device.netbird.cloud"},
		ScreenSharing: ScreenSharing{Authorized: false, Available: true, Address: "device.netbird.cloud"}}}}
	got := SanitizeSnapshot(s).Peers[0]
	if got.Hostname.Hostname != "" || got.FileSharing.Available || got.FileSharing.Address != "" || got.ScreenSharing.Available {
		t.Fatalf("unsafe provider data survived: %#v", got)
	}

	host := "studio.network.mesh.nexal.systems"
	s.Peers[0] = Peer{Hostname: HostnameStatus{State: "ready", Hostname: host}, PQ: PQProtected, QuantumProfile: experimentalQuantumProfile, PQExpiresAt: time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano), PQVerifiedAt: time.Now().UTC().Format(time.RFC3339Nano),
		FileSharing:   FileSharing{Authorized: true, Available: true, Address: host},
		ScreenSharing: ScreenSharing{Authorized: true, Available: true, Address: host}}
	got = SanitizeSnapshot(s).Peers[0]
	if !got.FileSharing.Available || !got.ScreenSharing.Available {
		t.Fatalf("safe sharing removed: %#v", got)
	}
}

func TestStrictPQReadyRequiresRuntimePeerEvidence(t *testing.T) {
	now := time.Now().UTC()
	s := Status{PQ: PQProtected, Peers: []Peer{{Lifecycle: LifecycleConnected, PQ: PQProtected, QuantumProfile: experimentalQuantumProfile, PQExpiresAt: time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano), PQVerifiedAt: now.Format(time.RFC3339Nano)}}}
	if !s.StrictPQReadyAt(now, 2*time.Minute) {
		t.Fatal("valid peer evidence rejected")
	}
	s.Peers[0].PQVerifiedAt = ""
	if s.StrictPQReadyAt(now, 2*time.Minute) {
		t.Fatal("missing runtime verification accepted")
	}
	s.Peers[0].PQVerifiedAt = now.Add(-3 * time.Minute).Format(time.RFC3339Nano)
	if s.StrictPQReadyAt(now, 2*time.Minute) {
		t.Fatal("stale verification accepted")
	}
}

func TestIsNexalHostnameAcceptsOnlyPlainDNSNames(t *testing.T) {
	const suffix = ".mesh.nexal.systems"
	for host, want := range map[string]bool{
		"studio.network" + suffix:        true,
		"Studio.My-Network" + suffix:     true,
		"iphone-28-93.peers" + suffix:    true,
		strings.Repeat("a", 63) + suffix: true,

		suffix:                           false, // no host label
		"mesh.nexal.systems":             false,
		"studio" + suffix + ".evil.com":  false,
		"studio..network" + suffix:       false,
		"-studio" + suffix:               false,
		"studio-" + suffix:               false,
		strings.Repeat("a", 64) + suffix: false,
		"stu dio" + suffix:               false,
		"user@host" + suffix:             false,
		"a/b" + suffix:                   false,
		// Each of these ends in the mesh suffix but, placed after "smb://" or
		// "vnc://", names a different host or carries a port, query or escape.
		"other.example#" + suffix:      false,
		"other.example?x=" + suffix:    false,
		"other.example:5900" + suffix:  false,
		"other.example%2f" + suffix:    false,
		"[fe80::1]" + suffix:           false,
		"studio\x00.network" + suffix:  false,
		"st\u00fcdio.network" + suffix: false,
		"studio_1.network" + suffix:    false,
	} {
		if got := isNexalHostname(host); got != want {
			t.Errorf("isNexalHostname(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestSanitizeSnapshotRejectsHostnameThatRedirectsALink(t *testing.T) {
	host := "other.example#.mesh.nexal.systems"
	now := time.Now().UTC()
	s := Status{Peers: []Peer{{Hostname: HostnameStatus{State: "ready", Hostname: host}, PQ: PQProtected, QuantumProfile: experimentalQuantumProfile,
		PQExpiresAt: now.Add(time.Minute).Format(time.RFC3339Nano), PQVerifiedAt: now.Format(time.RFC3339Nano),
		FileSharing:   FileSharing{Authorized: true, Available: true, Address: host},
		ScreenSharing: ScreenSharing{Authorized: true, Available: true, Address: host}}}}
	got := SanitizeSnapshot(s).Peers[0]
	if got.Hostname.State != "unavailable" || got.Hostname.Hostname != "" || got.FileSharing.Available || got.FileSharing.Address != "" ||
		got.ScreenSharing.Available || got.ScreenSharing.Address != "" {
		t.Fatalf("link-redirecting hostname survived: %#v", got)
	}
}
