package remoteinference

import (
	"context"
	"sync"
	"testing"
	"time"
)

// ringCoord serves one task whose ring gains this Mac's address only after a few polls.
type ringCoord struct {
	mu      sync.Mutex
	polls   int
	joinAt  int // poll number from which the ring lists this Mac
	gone    bool
	reports []Report
}

func (c *ringCoord) RemoteInferenceTasks(context.Context, string) ([]Task, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.polls++
	if c.gone {
		return nil, nil
	}
	t := Task{ID: "t", PoolRing: []string{"10.0.0.9:1", ""}, PoolRingLAN: []string{"192.168.1.9:1", ""}}
	if c.polls >= c.joinAt {
		t.PoolRing[1], t.PoolRingLAN[1] = "10.0.0.2:1", "192.168.1.2:1"
	}
	return []Task{t}, nil
}

func (c *ringCoord) ReportRemoteInference(_ context.Context, _ string, r Report) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reports = append(c.reports, r)
	return nil
}

func TestWaitForRingReturnsRingOnceThisMacIsAtItsRankAndHeartbeatsMeanwhile(t *testing.T) {
	c := &ringCoord{joinAt: 4}
	r := &Runner{Coord: c, HostID: "h", PoolPoll: time.Millisecond, Heartbeat: 0}
	ring, lan, ok := r.waitForRing(context.Background(), Task{ID: "t"}, 1, "10.0.0.2:1", poolStatus{state: "joining"})
	if !ok {
		t.Fatal("waitForRing gave up, want the ring")
	}
	if len(ring) != 2 || ring[1] != "10.0.0.2:1" || len(lan) != 2 || lan[1] != "192.168.1.2:1" {
		t.Fatalf("ring = %v lan = %v, want this Mac at rank 1 in both", ring, lan)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.polls != c.joinAt {
		t.Errorf("polled %d times, want %d (stop as soon as the ring is complete)", c.polls, c.joinAt)
	}
	// Each poll before the ring completed is past the zero heartbeat, so it reports progress.
	if len(c.reports) != c.joinAt-1 {
		t.Fatalf("sent %d heartbeats, want %d", len(c.reports), c.joinAt-1)
	}
	for _, rep := range c.reports {
		if rep.TaskID != "t" || rep.State != "joining" {
			t.Fatalf("heartbeat = %+v, want task t in state joining", rep)
		}
	}
}

func TestWaitForRingWrongAddressAtRankKeepsWaiting(t *testing.T) {
	c := &ringCoord{joinAt: 1} // rank 1 is filled from the start, but by another address
	r := &Runner{Coord: c, HostID: "h", PoolPoll: time.Millisecond, Heartbeat: time.Hour}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, _, ok := r.waitForRing(ctx, Task{ID: "t"}, 1, "10.0.0.3:1", poolStatus{}); ok {
		t.Fatal("waitForRing accepted a ring holding another Mac at this rank")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.polls < 2 {
		t.Errorf("polled %d times, want it to keep polling until cancelled", c.polls)
	}
	if len(c.reports) != 0 {
		t.Errorf("sent %d heartbeats inside an hour-long heartbeat interval, want 0", len(c.reports))
	}
}

func TestWaitForRingGivesUpWhenTheTaskEnds(t *testing.T) {
	c := &ringCoord{joinAt: 1 << 30, gone: true}
	r := &Runner{Coord: c, HostID: "h", PoolPoll: time.Millisecond, Heartbeat: 0}
	ring, lan, ok := r.waitForRing(context.Background(), Task{ID: "t"}, 1, "10.0.0.2:1", poolStatus{})
	if ok || ring != nil || lan != nil {
		t.Fatalf("waitForRing after the task ended = %v %v %v, want nil nil false", ring, lan, ok)
	}
	if len(c.reports) != 0 {
		t.Errorf("reported %d times for a task that no longer exists, want 0", len(c.reports))
	}
}
