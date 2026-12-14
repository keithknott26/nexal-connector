package remoteinference

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
)

// A pool leader with no free port in its range fails the request at the "pool" step, before any
// forwarder or helper is started, and leaves the other requests' port reservations as they were.
func TestPoolLeaderFailsWhenNoPortIsFree(t *testing.T) {
	coord := &fakeCoord{}
	r := &Runner{
		Coord: coord, Port: 18611, MaxPort: 18612,
		used:   map[int]bool{18611: true, 18612: true},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		// Any helper start would fail loudly rather than pass unnoticed.
		Exe: "/nonexistent/nexal",
	}
	r.poolLeader(context.Background(), Task{ID: "task-1", ModelID: "big", PoolID: "pool-1"}, "127.0.0.1")

	coord.mu.Lock()
	reports := append([]Report(nil), coord.reports...)
	coord.mu.Unlock()
	if len(reports) != 1 {
		t.Fatalf("reports = %+v, want exactly one failure", reports)
	}
	got := reports[0]
	if got.State != "failed" || got.Step != "pool" || got.Endpoint != "" {
		t.Fatalf("report = %+v, want failed/pool with no endpoint", got)
	}
	if !strings.Contains(got.Detail, "no free port between 18611 and 18612") {
		t.Fatalf("detail = %q, want the exhausted range", got.Detail)
	}
	if !r.used[18611] || !r.used[18612] || len(r.used) != 2 {
		t.Fatalf("port reservations changed: %v", r.used)
	}
}
