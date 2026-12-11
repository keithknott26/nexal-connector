package presence

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"
)

// newWakeClient returns a Client whose clock the test advances by hand, with
// relayWake driven directly rather than through a scripted stream.
func newWakeClient(t *testing.T, wake WakeSender) (*Client, *time.Time) {
	t.Helper()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c, err := New(Options{
		HostID: "self",
		Dial:   func(context.Context) (Conn, error) { return nil, errors.New("unused") },
		Wake:   wake,
		Clock:  func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	return c, &now
}

func wakeEvent(id string) event {
	return event{V: 1, Type: "wake.request", RequestID: id, TargetHostID: "other", MACs: []string{"3c:22:fb:01:02:03"}}
}

func TestRelayWakeDisabledRecordsNothing(t *testing.T) {
	c, _ := newWakeClient(t, nil)
	c.relayWake(wakeEvent("r1"))
	if !c.lastWake.IsZero() || len(c.wakeIDs) != 0 {
		t.Fatalf("disabled relay changed state: lastWake=%v ids=%v", c.lastWake, c.wakeIDs)
	}
}

// A failed send still consumes the request id and the rate-limit slot, so a
// coordinator retrying the same request (or a burst of new ones) cannot turn a
// broken interface into a packet storm.
func TestRelayWakeFailureStillDedupesAndRateLimits(t *testing.T) {
	calls := 0
	c, now := newWakeClient(t, func([]net.HardwareAddr) (int, error) {
		calls++
		return 0, errors.New("no usable interface")
	})
	c.relayWake(wakeEvent("r1"))
	c.relayWake(wakeEvent("r1")) // duplicate
	c.relayWake(wakeEvent("r2")) // same instant: rate limited
	if calls != 1 {
		t.Fatalf("Wake called %d times, want 1", calls)
	}
	*now = now.Add(wakeMinSpacing)
	c.relayWake(wakeEvent("r2"))
	if calls != 2 {
		t.Fatalf("Wake called %d times after spacing elapsed, want 2", calls)
	}
}

// The de-duplication memory is bounded: once more than recentWakeIDs requests
// have been relayed, the oldest id is forgotten while the newest stays known.
func TestRelayWakeDedupMemoryIsBounded(t *testing.T) {
	var relayed []int
	n := 0
	c, now := newWakeClient(t, func([]net.HardwareAddr) (int, error) {
		relayed = append(relayed, n)
		return 1, nil
	})
	for n = 0; n <= recentWakeIDs; n++ {
		c.relayWake(wakeEvent(fmt.Sprintf("r%d", n)))
		*now = now.Add(wakeMinSpacing)
	}
	if len(relayed) != recentWakeIDs+1 {
		t.Fatalf("relayed %d wakes, want %d", len(relayed), recentWakeIDs+1)
	}
	if len(c.wakeIDs) != recentWakeIDs {
		t.Fatalf("remembered %d ids, want %d", len(c.wakeIDs), recentWakeIDs)
	}
	c.relayWake(wakeEvent(fmt.Sprintf("r%d", recentWakeIDs))) // newest: still a duplicate
	if len(relayed) != recentWakeIDs+1 {
		t.Fatal("newest request id was relayed again")
	}
	c.relayWake(wakeEvent("r0")) // oldest: evicted, so relayed again
	if len(relayed) != recentWakeIDs+2 {
		t.Fatal("evicted request id was not relayed again")
	}
}
