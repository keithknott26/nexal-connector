package pager

import (
	"context"
	"errors"
	"testing"
)

// Portable must refuse an unusable cache size before any page crosses the
// transport, and must never mark a report verified when it stopped early.
func TestPortableRefusesInvalidCacheBeforeTransport(t *testing.T) {
	c, _, _ := setup(t, 4)
	for _, slots := range []int{0, 4, 17} {
		r, err := Portable(context.Background(), c, slots)
		if err == nil {
			t.Fatalf("slots %d accepted", slots)
		}
		if r.Verified || r.VerifiedBytes != 0 {
			t.Fatalf("slots %d: unverified run reported progress: %+v", slots, r)
		}
		if r.LogicalBytes != 4*PageSize || r.CachePayloadLimitBytes != slots*PageSize {
			t.Fatalf("slots %d: sizing not reported: %+v", slots, r)
		}
	}
	if s := c.Stats(); s.Puts != 0 || s.Gets != 0 {
		t.Fatalf("invalid cache reached the transport: %+v", s)
	}
}

func TestPortableStopsOnCancelledContext(t *testing.T) {
	c, _, _ := setup(t, 4)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, err := Portable(ctx, c, 1)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v, want context.Canceled", err)
	}
	if r.Verified || r.VerifiedBytes != 0 {
		t.Fatalf("cancelled run reported progress: %+v", r)
	}
	if s := c.Stats(); s.Puts != 0 || s.Gets != 0 {
		t.Fatalf("cancelled run reached the transport: %+v", s)
	}
}
