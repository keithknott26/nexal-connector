package lab

import (
	"context"
	"testing"
	"time"
)

// observeMemory samples every 100ms but keeps only the last 16 snapshots, so
// a long native workload cannot grow the report without bound. After about
// 25 ticks the window must be full, still in capture order, and end with the
// most recent sample rather than the first 16 taken.
func TestMemoryObserverKeepsOnlyTheLatestSixteenSamplesInOrder(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := observeMemory(ctx)
	time.Sleep(2500 * time.Millisecond)
	stoppedAt := time.Now()
	samples := stop()
	if len(samples) != 16 {
		t.Fatalf("got %d samples, want the 16-sample window to be full", len(samples))
	}
	for i := 1; i < len(samples); i++ {
		if !samples[i].CapturedAt.After(samples[i-1].CapturedAt) {
			t.Fatalf("sample %d captured at %v, not after sample %d at %v",
				i, samples[i].CapturedAt, i-1, samples[i-1].CapturedAt)
		}
	}
	// Keeping the first 16 would end around 1.6s, some 900ms before the stop.
	if lag := stoppedAt.Sub(samples[len(samples)-1].CapturedAt); lag > 400*time.Millisecond {
		t.Fatalf("newest kept sample is %v old; the window did not slide", lag)
	}
}
