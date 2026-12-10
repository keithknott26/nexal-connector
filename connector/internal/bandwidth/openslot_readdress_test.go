package bandwidth

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"
)

// When the tunnel address changes while a slot is open, reopening the same port on the new
// address must not orphan the listener on the old one: Stop has to close both.
func TestOpenSlotOnNewAddressClosesTheStaleListener(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := NewServer()
	defer srv.Stop()
	port := SlotPort("readdress-test")
	if err := srv.OpenSlot(ctx, "127.0.0.1", port, time.Minute); err != nil {
		t.Skipf("cannot listen on 127.0.0.1:%d: %v", port, err)
	}
	if err := srv.OpenSlot(ctx, "127.0.0.2", port, time.Minute); err != nil {
		t.Skipf("cannot listen on 127.0.0.2:%d: %v", port, err)
	}
	if got := srv.OpenSlots(); got != 1 {
		t.Fatalf("OpenSlots = %d, want 1", got)
	}
	old := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if c, err := net.DialTimeout("tcp", old, time.Second); err == nil {
		c.Close()
		t.Fatalf("listener on the stale address %s is still accepting", old)
	}
	srv.Stop()
	fresh := net.JoinHostPort("127.0.0.2", strconv.Itoa(port))
	if c, err := net.DialTimeout("tcp", fresh, time.Second); err == nil {
		c.Close()
		t.Fatalf("listener on %s still accepting after Stop", fresh)
	}
}
