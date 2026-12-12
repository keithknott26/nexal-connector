package presence

import (
	"context"
	"testing"
)

// TestHandleNudgeEvents covers the coordinator's bandwidth.request,
// selftest.request and status.request dispatch: each callback fires only for a
// well-formed frame addressed to this host, and a nil callback is a no-op.
func TestHandleNudgeEvents(t *testing.T) {
	type bwCall struct{ requestID, requester string }
	var bw []bwCall
	selfTests, refreshes := 0, 0
	c, err := New(Options{
		HostID:        "self",
		Dial:          func(context.Context) (Conn, error) { return nil, nil },
		BandwidthOpen: func(id, requester string) { bw = append(bw, bwCall{id, requester}) },
		SelfTest:      func() { selfTests++ },
		StatusRefresh: func() { refreshes++ },
	})
	if err != nil {
		t.Fatal(err)
	}

	frames := []string{
		`{"v":1,"type":"bandwidth.request","requestId":"r1","requesterHostId":"peer"}`,
		`{"v":1,"type":"bandwidth.request","requestId":"r2","requesterHostId":"self"}`,   // own host: ignored
		`{"v":1,"type":"bandwidth.request","requestId":"","requesterHostId":"peer"}`,     // missing id: ignored
		`{"v":1,"type":"bandwidth.request","requestId":"r3","requesterHostId":"bad id"}`, // invalid requester
		`{"v":1,"type":"selftest.request","targetHostId":"self"}`,
		`{"v":1,"type":"selftest.request","targetHostId":"other"}`, // not this host
		`{"v":1,"type":"selftest.request"}`,                        // no target
		`{"v":1,"type":"status.request"}`,
		`{"v":1,"type":"status.request"}`,
	}
	for _, f := range frames {
		if c.handle([]byte(f)) {
			t.Fatalf("%s reported as a snapshot", f)
		}
	}
	if len(bw) != 1 || bw[0] != (bwCall{"r1", "peer"}) {
		t.Fatalf("BandwidthOpen calls = %+v, want one for r1/peer", bw)
	}
	if selfTests != 1 {
		t.Fatalf("SelfTest called %d times, want 1", selfTests)
	}
	if refreshes != 2 {
		t.Fatalf("StatusRefresh called %d times, want 2", refreshes)
	}

	// With every callback nil the same frames must not panic.
	quiet, err := New(Options{HostID: "self", Dial: func(context.Context) (Conn, error) { return nil, nil }})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range frames {
		quiet.handle([]byte(f))
	}
}
