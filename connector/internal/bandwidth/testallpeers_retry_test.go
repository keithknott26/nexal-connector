package bandwidth

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"nexal/connector/internal/mesh"
)

// A failed first attempt is retried once after a short pause, and the retry's reading is
// what gets recorded.
func TestTestAllPeersRetriesOnceAndRecordsTheRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := NewRunner(slog.New(slog.DiscardHandler))
	var asked atomic.Int32
	r.SetOpener(func(ctx context.Context, addr string) error {
		if asked.Add(1) == 1 {
			return errors.New("coordinator unreachable")
		}
		return r.server.StartOnce(ctx, "127.0.0.1", time.Minute)
	})
	provider := staticProvider{mesh.Status{Peers: []mesh.Peer{
		{ID: "p1", Name: "studio", Lifecycle: mesh.LifecycleConnected, TunnelAddress: "127.0.0.1"},
	}}}
	r.testAllPeers(ctx, provider, false)

	if got := asked.Load(); got != 2 {
		t.Fatalf("opener called %d times, want exactly one retry (2)", got)
	}
	res, ok := r.Results()["p1"]
	if !ok || res.DownloadMbps <= 0 || res.Error != "" {
		t.Fatalf("result = %+v (ok=%v), want the retry's successful reading", res, ok)
	}
}

// Cancelling during the pause before the retry returns promptly, makes no second attempt
// and records nothing.
func TestTestAllPeersStopsDuringRetryPause(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := NewRunner(slog.New(slog.DiscardHandler))
	var asked atomic.Int32
	r.SetOpener(func(context.Context, string) error {
		asked.Add(1)
		time.AfterFunc(100*time.Millisecond, cancel)
		return errors.New("coordinator unreachable")
	})
	provider := staticProvider{mesh.Status{Peers: []mesh.Peer{
		{ID: "p1", Name: "studio", Lifecycle: mesh.LifecycleConnected, TunnelAddress: "127.0.0.1"},
		{ID: "p2", Name: "studio2", Lifecycle: mesh.LifecycleConnected, TunnelAddress: "127.0.0.1"},
	}}}
	start := time.Now()
	r.testAllPeers(ctx, provider, false)

	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("testAllPeers took %v after cancellation, want it to abandon the 3s retry pause", elapsed)
	}
	if got := asked.Load(); got != 1 {
		t.Fatalf("opener called %d times, want 1 (no retry, no second peer)", got)
	}
	if n := len(r.Results()); n != 0 {
		t.Fatalf("results = %d, want none", n)
	}
}
