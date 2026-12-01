package bandwidth

import (
	"testing"

	"nexal/connector/internal/mesh"
)

func TestFailedResultCarriesPeerAndReason(t *testing.T) {
	peer := mesh.Peer{ID: "p1", Name: "box", TunnelAddress: "10.0.0.2"}
	r := failedResult(peer, "boom")
	if r.PeerID != "p1" || r.PeerName != "box" || r.TunnelAddress != "10.0.0.2" {
		t.Fatalf("peer fields not copied: %+v", r)
	}
	if r.Error != "boom" || r.PayloadBytes != DefaultPayloadBytes || r.MeasuredAt.IsZero() {
		t.Fatalf("unexpected result: %+v", r)
	}
}
