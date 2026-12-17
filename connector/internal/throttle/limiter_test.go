package throttle

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// The achieved rate is the whole contract. A full bucket lets the first burst
// through free, and every later chunk costs burst/rate of virtual time, so 1000
// bytes at 1000 B/s with a 100-byte burst must take exactly 900 ms.
func TestShapedWriterAchievesConfiguredRate(t *testing.T) {
	clock := newFakeClock()
	limiter, err := NewLimiter(1000, 100, clock)
	if err != nil {
		t.Fatal(err)
	}
	var sink bytes.Buffer
	w, err := NewWriter(context.Background(), &sink, limiter)
	if err != nil {
		t.Fatal(err)
	}
	start := clock.Now()
	done := make(chan error, 1)
	go func() {
		_, err := w.Write(bytes.Repeat([]byte("x"), 1000))
		done <- err
	}()
	// Nine waits: ten chunks, the first paid for by the initial burst.
	for i := 0; i < 9; i++ {
		if !clock.waitForWaiter() {
			t.Fatal("limiter stopped waiting before the payload was shaped")
		}
		clock.advanceToEarliest()
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if sink.Len() != 1000 {
		t.Fatalf("wrote %d bytes, want 1000", sink.Len())
	}
	if elapsed := clock.Now().Sub(start); elapsed != 900*time.Millisecond {
		t.Fatalf("shaping took %v of virtual time, want 900ms", elapsed)
	}
}

// Burst exists so small writes do not pay a shaping delay they cannot amortise:
// a write that fits the bucket must not touch the clock at all.
func TestBurstIsNotDelayedAndIsSpentOnce(t *testing.T) {
	clock := newFakeClock()
	limiter, _ := NewLimiter(1000, 100, clock)
	w, _ := NewWriter(context.Background(), io.Discard, limiter)
	if _, err := w.Write(make([]byte, 100)); err != nil {
		t.Fatal(err)
	}
	if clock.waiterCount() != 0 {
		t.Fatal("a write inside the burst waited on the clock")
	}
	// The bucket is now empty, so the next byte must wait rather than being
	// granted a second free burst.
	go func() { _, _ = w.Write(make([]byte, 1)) }()
	if !clock.waitForWaiter() {
		t.Fatal("a write past the burst was not delayed")
	}
}

// An hours-long Time Machine upload must abort when the owner pauses, and abort
// now: a limiter that only notices cancellation at the end of its sleep would
// hold a paused transfer open for the remainder of its shaping delay.
func TestCancellationReturnsWithoutWaitingOutTheDelay(t *testing.T) {
	clock := newFakeClock()
	limiter, _ := NewLimiter(1000, 100, clock)
	ctx, cancel := context.WithCancel(context.Background())
	w, _ := NewWriter(ctx, io.Discard, limiter)
	if _, err := w.Write(make([]byte, 100)); err != nil { // spend the burst
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := w.Write(make([]byte, 100))
		done <- err
	}()
	if !clock.waitForWaiter() {
		t.Fatal("the second write did not block")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled write returned %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		// Virtual time never advanced, so a pass here means the limiter woke on
		// the context rather than on its timer.
		t.Fatal("cancelled write did not return promptly")
	}
	if clock.waiterCount() != 0 {
		t.Fatal("a cancelled wait left a timer registered")
	}
}

// Concurrent shaped streams share one uplink, so they share one limiter. Under
// -race this also asserts the accounting is not merely lucky.
func TestConcurrentWritersShareOneLimiter(t *testing.T) {
	clock := newFakeClock()
	limiter, _ := NewLimiter(4096, 64, clock)
	go clock.pump()
	defer clock.stop()
	var wg sync.WaitGroup
	var mu sync.Mutex
	total := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var sink bytes.Buffer
			w, err := NewWriter(context.Background(), &sink, limiter)
			if err != nil {
				t.Error(err)
				return
			}
			if _, err := w.Write(make([]byte, 512)); err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			total += sink.Len()
			mu.Unlock()
		}()
	}
	// A live policy change mid-transfer must not corrupt the accounting either.
	limiter.SetRate(8192)
	wg.Wait()
	if total != 8*512 {
		t.Fatalf("shaped %d bytes across writers, want %d", total, 8*512)
	}
}

// Unlimited is an explicit mode, not an accident, and it must cost nothing: no
// timers, no accounting, no clock reads that could block.
func TestUnlimitedRateNeverWaits(t *testing.T) {
	clock := newFakeClock()
	limiter, _ := NewLimiter(0, 64, clock)
	w, _ := NewWriter(context.Background(), io.Discard, limiter)
	if _, err := w.Write(make([]byte, 1<<20)); err != nil {
		t.Fatal(err)
	}
	if clock.waiterCount() != 0 {
		t.Fatal("unlimited mode shaped a write")
	}
}

// The reader is the symmetric half: it short-reads at the burst so a caller with
// a large buffer still observes progress at the shaped rate instead of stalling.
func TestShapedReaderPaysPerBurst(t *testing.T) {
	clock := newFakeClock()
	limiter, _ := NewLimiter(1000, 100, clock)
	r, err := NewReader(context.Background(), strings.NewReader(strings.Repeat("y", 250)), limiter)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 250)
	n, err := r.Read(buf)
	if err != nil || n != 100 {
		t.Fatalf("read %d bytes (%v), want a 100-byte burst-sized read", n, err)
	}
	if clock.waiterCount() != 0 {
		t.Fatal("the first read inside the burst waited")
	}
}

func TestLimiterRejectsUnusableConfiguration(t *testing.T) {
	clock := newFakeClock()
	if _, err := NewLimiter(1000, 0, clock); err == nil {
		t.Error("a zero burst was accepted; every write would sleep forever")
	}
	if _, err := NewLimiter(1000, 64, nil); err == nil {
		t.Error("a limiter without a clock was accepted")
	}
	limiter, _ := NewLimiter(1000, 64, clock)
	if _, err := limiter.reserve(65); err == nil {
		t.Error("a reservation larger than the burst was accepted")
	}
	if _, err := NewWriter(context.Background(), nil, limiter); err == nil {
		t.Error("a writer without a sink was accepted")
	}
	if _, err := NewReader(nil, strings.NewReader(""), limiter); err == nil {
		t.Error("a reader without a context was accepted")
	}
}

// Idle time must refill the bucket only up to Burst: a transfer that sat idle
// for an hour may not bank an hour of credit and then exceed the policy rate.
func TestIdleRefillIsCappedAtBurst(t *testing.T) {
	clock := newFakeClock()
	limiter, _ := NewLimiter(1000, 100, clock)
	clock.advance(time.Hour)
	if delay, err := limiter.reserve(100); err != nil || delay != 0 {
		t.Fatalf("first burst after idle: delay=%v err=%v, want free", delay, err)
	}
	// The bucket held 100 tokens, not 3.6M, so a second burst owes 100ms.
	delay, err := limiter.reserve(100)
	if err != nil {
		t.Fatal(err)
	}
	if delay != 100*time.Millisecond {
		t.Fatalf("second burst delay = %v, want 100ms (idle credit leaked past burst)", delay)
	}
}

// SetRate must credit elapsed time at the OLD rate before switching, and keep
// any outstanding deficit rather than re-basing it.
func TestSetRateSettlesElapsedTimeAtOldRate(t *testing.T) {
	clock := newFakeClock()
	limiter, _ := NewLimiter(1000, 100, clock)
	if _, err := limiter.reserve(100); err != nil { // drain the bucket
		t.Fatal(err)
	}
	clock.advance(50 * time.Millisecond) // earns 50 tokens at 1000 B/s
	limiter.SetRate(100)
	// 50 tokens in hand at the new 100 B/s rate: reserving 100 leaves a 50-token
	// deficit, i.e. 500ms. Crediting the 50ms at the new rate would give 5 tokens
	// and a 950ms delay.
	delay, err := limiter.reserve(100)
	if err != nil {
		t.Fatal(err)
	}
	if delay != 500*time.Millisecond {
		t.Fatalf("delay after SetRate = %v, want 500ms", delay)
	}
}

// Wait's cheap exits must not touch the bucket: a context that is already done
// fails before any tokens are reserved, and a non-positive size is free.
func TestWaitShortCircuitsWithoutSpendingTokens(t *testing.T) {
	clock := newFakeClock()
	limiter, _ := NewLimiter(1000, 100, clock)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := limiter.Wait(ctx, 100); !errors.Is(err, context.Canceled) {
		t.Fatalf("Wait on a cancelled context = %v, want context.Canceled", err)
	}
	for _, n := range []int64{0, -5} {
		if err := limiter.Wait(context.Background(), n); err != nil {
			t.Fatalf("Wait(%d) = %v, want nil", n, err)
		}
	}
	// The full burst must still be available: nothing above was charged.
	if err := limiter.Wait(context.Background(), 100); err != nil {
		t.Fatal(err)
	}
	if clock.waiterCount() != 0 {
		t.Fatal("a wait inside an untouched burst blocked, so an earlier call spent tokens")
	}
}

// A zero-length read is a no-op that must not be charged or delayed, and a
// cancelled context makes the shaped read fail without reading the source.
func TestShapedReaderZeroLengthAndCancelledReads(t *testing.T) {
	clock := newFakeClock()
	limiter, _ := NewLimiter(1000, 100, clock)
	src := strings.NewReader("data")
	ctx, cancel := context.WithCancel(context.Background())
	r, _ := NewReader(ctx, src, limiter)

	if n, err := r.Read(nil); n != 0 || err != nil {
		t.Fatalf("zero-length Read = (%d, %v), want (0, nil)", n, err)
	}
	cancel()
	if n, err := r.Read(make([]byte, 4)); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("Read on a cancelled context = (%d, %v), want (0, context.Canceled)", n, err)
	}
	if src.Len() != 4 {
		t.Fatalf("the source was read despite cancellation; %d bytes left, want 4", src.Len())
	}
}

// countingWriter reports a fixed count regardless of what it was handed, which is
// how a buggy sink breaks the io.Writer contract.
type countingWriter struct{ n int }

func (c countingWriter) Write([]byte) (int, error) { return c.n, nil }

// An impossible count from the sink must not leak out of the shaper: io.Copy and
// every other caller trust 0 <= n <= len(p), so an inflated or negative total would
// corrupt their accounting instead of failing loudly.
func TestShapedWriterRefusesAnInvalidCountFromTheSink(t *testing.T) {
	for _, n := range []int{-1, 65} {
		limiter, _ := NewLimiter(0, 64, newFakeClock())
		w, _ := NewWriter(context.Background(), countingWriter{n: n}, limiter)
		got, err := w.Write(make([]byte, 100))
		if !errors.Is(err, errInvalidWrite) {
			t.Fatalf("sink count %d: err = %v, want errInvalidWrite", n, err)
		}
		if got != 0 {
			t.Fatalf("sink count %d: reported %d bytes written, want 0", n, got)
		}
	}
	// A short but valid count still surfaces as io.ErrShortWrite with the true total.
	limiter, _ := NewLimiter(0, 64, newFakeClock())
	w, _ := NewWriter(context.Background(), countingWriter{n: 10}, limiter)
	if got, err := w.Write(make([]byte, 100)); !errors.Is(err, io.ErrShortWrite) || got != 10 {
		t.Fatalf("short sink: (%d, %v), want (10, io.ErrShortWrite)", got, err)
	}
}

// countingReader reports a fixed count regardless of the buffer it was handed, which
// is how a buggy source breaks the io.Reader contract.
type countingReader struct{ n int }

func (c countingReader) Read([]byte) (int, error) { return c.n, nil }

// The Reader mirror of the sink check: a count outside [0, len(p)] — where len(p) is
// the burst-clamped request, the only bytes charged and paced — must fail loudly
// rather than reach a caller that slices its buffer with it.
func TestShapedReaderRefusesAnInvalidCountFromTheSource(t *testing.T) {
	for _, n := range []int{-1, 65} {
		limiter, _ := NewLimiter(0, 64, newFakeClock())
		r, _ := NewReader(context.Background(), countingReader{n: n}, limiter)
		got, err := r.Read(make([]byte, 100))
		if !errors.Is(err, errInvalidRead) {
			t.Fatalf("source count %d: err = %v, want errInvalidRead", n, err)
		}
		if got != 0 {
			t.Fatalf("source count %d: reported %d bytes read, want 0", n, got)
		}
	}
	// A short but valid count passes through unchanged.
	limiter, _ := NewLimiter(0, 64, newFakeClock())
	r, _ := NewReader(context.Background(), countingReader{n: 64}, limiter)
	if got, err := r.Read(make([]byte, 100)); err != nil || got != 64 {
		t.Fatalf("full-burst source: (%d, %v), want (64, nil)", got, err)
	}
}
