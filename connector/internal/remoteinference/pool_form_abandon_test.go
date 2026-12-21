package remoteinference

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// formLeader is a leader that has published a ring address on ringPort and is
// about to form a pool. addr is left empty so planRing opens no relays.
func formLeader(exe string, coord *fakeCoord, ringPort int) *leader {
	r := &Runner{
		Exe: exe, Coord: coord, PoolPoll: 10 * time.Second, FormWait: time.Minute,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		used:   map[int]bool{ringPort: true},
	}
	return &leader{
		r: r, t: Task{ID: "task-1", ModelID: "big", PoolSize: 2},
		fwd: &Forwarder{}, ringPort: ringPort, ringAddr: "100.64.0.1:5000",
	}
}

// checkAbandoned asserts that a failed form kept this Mac serving alone: one
// failure counted, the next try backed off, the ring port released and the ring
// address withdrawn, and the reason passed on to the coordinator.
func checkAbandoned(t *testing.T, l *leader, coord *fakeCoord, ringPort int, wantReason string) {
	t.Helper()
	if l.failures != 1 {
		t.Fatalf("failures = %d, want 1", l.failures)
	}
	if wait := time.Until(l.nextTry); wait < 20*time.Second || wait > poolBackoff(1) {
		t.Fatalf("nextTry is %v away, want about %v", wait, poolBackoff(1))
	}
	if l.ringPort != 0 || l.ringAddr != "" || l.r.used[ringPort] {
		t.Fatalf("ring not left: port %d addr %q used %v", l.ringPort, l.ringAddr, l.r.used[ringPort])
	}
	if l.pooled != nil {
		t.Fatal("pooled must stay unset after a failed form")
	}
	got := coord.last()
	if got.State != "ready" || got.Step != "pool" || !strings.Contains(got.Detail, "Could not form the pool") || !strings.Contains(got.Detail, wantReason) {
		t.Fatalf("last report = %+v, want ready/pool naming %q", got, wantReason)
	}
	if got.RingAddress == nil || *got.RingAddress != "" {
		t.Fatalf("last report ring = %v, want the ring address withdrawn", got.RingAddress)
	}
}

func TestFormAbandonsWhenPoolHelperCannotStart(t *testing.T) {
	coord := &fakeCoord{}
	// A short path: the report keeps only the last 150 characters of the reason, and a
	// macOS t.TempDir() path is long enough to push "could not start" out of it.
	l := formLeader("/nonexistent/nexal", coord, 47001)
	l.form(context.Background(), []string{"100.64.0.1:5000", "100.64.0.2:5000"}, nil)
	checkAbandoned(t, l, coord, 47001, "could not start")
}

func TestFormAbandonsWhenPoolHelperExitsBeforeAnswering(t *testing.T) {
	coord := &fakeCoord{}
	l := formLeader(script(t, `echo "ring connect refused" >&2; exit 4`), coord, 47002)
	done := make(chan struct{})
	go func() {
		l.form(context.Background(), []string{"100.64.0.1:5000", "100.64.0.2:5000"}, nil)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("form did not give up after the helper exited")
	}
	checkAbandoned(t, l, coord, 47002, "ring connect refused")
}
