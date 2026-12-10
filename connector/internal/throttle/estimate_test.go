package throttle

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// sample builds an observation with an exact implied rate, so percentile and
// headroom arithmetic can be asserted rather than eyeballed.
func sample(bytesPerSecond uint64, rtt time.Duration) Sample {
	return Sample{Bytes: bytesPerSecond, Elapsed: time.Second, RTT: rtt}
}

type fixedMetered struct{ state MeteredState }

func (f fixedMetered) Metered() MeteredState { return f.state }

// The cold start is the dangerous moment: no measurement exists, and the wrong
// default is an unshaped uplink during a multi-hour first backup.
func TestUnmeasuredEstimateIsConservativeNeverUnlimited(t *testing.T) {
	e, err := NewEstimator(newFakeClock(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := e.Estimate()
	if got.BytesPerSecond != ConservativeBytesPerSecond {
		t.Fatalf("cold start limit %d, want the conservative default %d", got.BytesPerSecond, ConservativeBytesPerSecond)
	}
	if got.BytesPerSecond == 0 || got.Source != "conservative-default" {
		t.Fatalf("cold start degraded to an unlimited or unexplained limit: %+v", got)
	}
	if got.MeteredStatus != "unknown" {
		t.Fatalf("metered status %q, want unknown when no OS signal exists", got.MeteredStatus)
	}
}

// One active test at setup, then passive forever. A second active test is refused
// rather than silently re-measuring, because repeated active tests burn the
// metered data cap §16 warns about.
func TestSetupMeasurementRunsOnceAndFailsSafe(t *testing.T) {
	e, _ := NewEstimator(newFakeClock(), nil)
	measured := sample(4<<20, 0) // 4 MiB/s
	calls := 0
	m := func(context.Context) (Sample, error) { calls++; return measured, nil }
	if err := e.RunSetupMeasurement(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	got := e.Estimate()
	if want := clampRate(float64(4<<20) * HeadroomFraction); got.BytesPerSecond != want {
		t.Fatalf("setup limit %d, want %d (headroom applied)", got.BytesPerSecond, want)
	}
	if got.Source != "setup-measurement" {
		t.Fatalf("source %q, want setup-measurement", got.Source)
	}
	if err := e.RunSetupMeasurement(context.Background(), m); err == nil || calls != 1 {
		t.Fatal("a second active speed test was allowed")
	}

	failing, _ := NewEstimator(newFakeClock(), nil)
	if err := failing.RunSetupMeasurement(context.Background(),
		func(context.Context) (Sample, error) { return Sample{}, errors.New("no route") }); err == nil {
		t.Fatal("a failed measurement was accepted")
	}
	if got := failing.Estimate(); got.BytesPerSecond != ConservativeBytesPerSecond {
		t.Fatalf("failed measurement produced %d, want the conservative default", got.BytesPerSecond)
	}
	// An implausible result is a failure, not a fast link.
	if err := failing.RunSetupMeasurement(context.Background(),
		func(context.Context) (Sample, error) { return Sample{Bytes: 1 << 40, Elapsed: time.Millisecond}, nil }); err == nil {
		t.Fatal("an implausible measurement was accepted")
	}
	if got := failing.Estimate(); got.BytesPerSecond != ConservativeBytesPerSecond {
		t.Fatal("an implausible measurement changed the limit")
	}
}

// Two concurrent setup calls must not both reach the network: the "already
// recorded" check alone passes for both because the rate is only stored after the
// measurer returns. The second caller is refused while the first is in flight,
// and a failed first measurement still leaves a retry possible.
func TestConcurrentSetupMeasurementRunsOnlyOneActiveTest(t *testing.T) {
	e, _ := NewEstimator(newFakeClock(), nil)
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	blocking := func(context.Context) (Sample, error) {
		calls.Add(1)
		close(started)
		<-release
		return Sample{}, errors.New("no route")
	}
	done := make(chan error, 1)
	go func() { done <- e.RunSetupMeasurement(context.Background(), blocking) }()
	<-started
	if err := e.RunSetupMeasurement(context.Background(),
		func(context.Context) (Sample, error) { calls.Add(1); return sample(4<<20, 0), nil }); err == nil {
		t.Fatal("a second setup measurement ran while the first was in flight")
	}
	close(release)
	if err := <-done; err == nil {
		t.Fatal("the failing first measurement reported success")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("measurer invoked %d times concurrently, want 1", got)
	}
	// The first attempt failed, so the in-flight guard must not have become a
	// permanent refusal.
	if err := e.RunSetupMeasurement(context.Background(),
		func(context.Context) (Sample, error) { return sample(4<<20, 0), nil }); err != nil {
		t.Fatalf("retry after a failed measurement refused: %v", err)
	}
	if got := e.Estimate(); got.Source != "setup-measurement" {
		t.Fatalf("source %q after a successful retry, want setup-measurement", got.Source)
	}
}

// The statistic is a trimmed low percentile, not a mean: the mean hides the slow
// observations, which are exactly what saturation feels like to the owner.
func TestPassiveEstimateUsesTrimmedLowPercentile(t *testing.T) {
	e, _ := NewEstimator(newFakeClock(), nil)
	// Rates in bytes/s, deliberately out of order, with one absurd fast outlier.
	for _, rate := range []uint64{300_000, 100_000, 500_000, 10_000_000, 200_000, 400_000} {
		if err := e.Observe(sample(rate, 0)); err != nil {
			t.Fatal(err)
		}
	}
	// Trim drops 100_000 and 10_000_000, leaving 200k/300k/400k/500k; p25 by
	// nearest rank is 300_000; headroom then applies.
	want := clampRate(300_000 * HeadroomFraction)
	got := e.Estimate()
	if got.BytesPerSecond != want {
		t.Fatalf("passive limit %d, want %d", got.BytesPerSecond, want)
	}
	if got.Source != "passive" {
		t.Fatalf("source %q, want passive", got.Source)
	}
	// A mean would sit far above this; assert the direction explicitly so a
	// future refactor cannot quietly reintroduce one.
	if got.BytesPerSecond > clampRate(1_000_000*HeadroomFraction) {
		t.Fatal("estimate looks like a mean, not a low percentile")
	}
}

func TestImplausibleSamplesAreRejected(t *testing.T) {
	e, _ := NewEstimator(newFakeClock(), nil)
	for name, s := range map[string]Sample{
		"no elapsed time":                  {Bytes: 1 << 20},
		"too small":                        {Bytes: 1024, Elapsed: time.Second},
		"faster than any residential link": {Bytes: 1 << 40, Elapsed: time.Millisecond},
		"negative elapsed":                 {Bytes: 1 << 20, Elapsed: -time.Second},
	} {
		if err := e.Observe(s); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if got := e.Estimate(); got.Source != "conservative-default" {
		t.Fatal("rejected samples still moved the estimate")
	}
}

// Latency, not throughput, is the saturation signal: RTT climbs sharply before
// throughput visibly plateaus, and it is free to observe.
func TestLatencyRiseBacksOffAndRecoversSlowly(t *testing.T) {
	e, _ := NewEstimator(newFakeClock(), nil)
	for i := 0; i < 4; i++ {
		if err := e.Observe(sample(1_000_000, 20*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	calm := e.Estimate()
	if calm.Saturated {
		t.Fatal("a steady 20 ms RTT was read as saturation")
	}
	if err := e.Observe(sample(1_000_000, 200*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	loaded := e.Estimate()
	if !loaded.Saturated || loaded.BytesPerSecond >= calm.BytesPerSecond {
		t.Fatalf("latency rise did not back the shaper off: %+v", loaded)
	}
	if loaded.Reason == calm.Reason {
		t.Fatal("the backoff is invisible; §26 requires a visible reason")
	}
	// Recovery must be slower than backoff, or the shaper oscillates.
	before := loaded.BytesPerSecond
	if err := e.Observe(sample(1_000_000, 20*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	recovered := e.Estimate()
	if recovered.Saturated {
		t.Fatal("a calm sample did not clear the saturation verdict")
	}
	if recovered.BytesPerSecond <= before {
		t.Fatal("no recovery after the link calmed down")
	}
	if recovered.BytesPerSecond >= calm.BytesPerSecond {
		t.Fatal("recovery was instant; multiplicative decrease must outpace increase")
	}
}

// The RTT baseline is evidence about one link and must expire like the samples
// do. An all-time minimum would read every sample on a longer-path link as
// saturation and hold the shaper at its floor for good.
func TestStaleRTTBaselineExpiresAfterALinkChange(t *testing.T) {
	clock := newFakeClock()
	e, _ := NewEstimator(clock, nil)
	for i := 0; i < 4; i++ {
		if err := e.Observe(sample(1_000_000, 10*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	// Inside the window a 5x rise is still saturation.
	clock.advance(sampleMaxAge - time.Minute)
	if err := e.Observe(sample(1_000_000, 50*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if !e.Estimate().Saturated {
		t.Fatal("a 5x RTT rise inside the baseline's lifetime was not read as saturation")
	}
	// Past it, the same steady RTT is the new link's own baseline.
	clock.advance(2 * time.Minute)
	for i := 0; i < 20; i++ {
		if err := e.Observe(sample(1_000_000, 50*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	got := e.Estimate()
	if got.Saturated {
		t.Fatal("a steady RTT on a new link is still judged against an expired baseline")
	}
	if want := uint64(1_000_000 * HeadroomFraction); got.BytesPerSecond != want {
		t.Fatalf("limit %d after the link calmed, want the unpenalised %d", got.BytesPerSecond, want)
	}
	// A genuine rise over the new baseline must still back off.
	if err := e.Observe(sample(1_000_000, 200*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if !e.Estimate().Saturated {
		t.Fatal("saturation went undetected against the refreshed baseline")
	}
}

// Sustained saturation must still make progress: an unbounded decrease ends at
// zero throughput, and the floor keeps a backup crawling rather than stopping.
func TestSustainedSaturationStopsAtAFloor(t *testing.T) {
	e, _ := NewEstimator(newFakeClock(), nil)
	if err := e.Observe(sample(1_000_000, 10*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		if err := e.Observe(sample(1_000_000, time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	got := e.Estimate()
	floor := clampRate(1_000_000 * HeadroomFraction * minPenalty)
	if got.BytesPerSecond < floor || got.BytesPerSecond > floor+1 {
		t.Fatalf("saturated limit %d, want the penalty floor near %d", got.BytesPerSecond, floor)
	}
	if got.BytesPerSecond < MinBytesPerSecond {
		t.Fatal("backoff fell below the validated policy floor")
	}
}

// Metered: throttle hard, keep going. The ceiling is a maximum, so it never
// raises a slower estimate, and it applies even where the owner chose unlimited.
func TestMeteredCeilingCapsButNeverRaises(t *testing.T) {
	fast, _ := NewEstimator(newFakeClock(), fixedMetered{MeteredYes})
	for i := 0; i < 4; i++ {
		_ = fast.Observe(sample(10<<20, 0))
	}
	got := fast.Estimate()
	if got.BytesPerSecond != MeteredCeilingBytesPerSecond {
		t.Fatalf("metered limit %d, want the metered ceiling %d", got.BytesPerSecond, MeteredCeilingBytesPerSecond)
	}
	if got.BytesPerSecond == 0 {
		t.Fatal("a metered path was paused instead of throttled")
	}
	if got.Source != "metered-ceiling" || got.MeteredStatus != "metered" {
		t.Fatalf("metered decision is not visible: %+v", got)
	}

	slow, _ := NewEstimator(newFakeClock(), fixedMetered{MeteredYes})
	for i := 0; i < 4; i++ {
		_ = slow.Observe(sample(70_000, 0))
	}
	if limit := slow.Estimate().BytesPerSecond; limit > MeteredCeilingBytesPerSecond {
		t.Fatalf("metered ceiling raised a slower estimate to %d", limit)
	}

	unmetered, _ := NewEstimator(newFakeClock(), fixedMetered{MeteredNo})
	if got := unmetered.Estimate(); got.MeteredStatus != "unmetered" ||
		got.BytesPerSecond != ConservativeBytesPerSecond {
		t.Fatalf("a known-unmetered path was capped: %+v", got)
	}
}

// Evidence expires. An owner who moved house or switched to a hotspot is on a
// different link, and yesterday's observation of the old one must not govern it.
func TestStalePassiveSamplesExpire(t *testing.T) {
	clock := newFakeClock()
	e, _ := NewEstimator(clock, nil)
	for i := 0; i < 4; i++ {
		_ = e.Observe(sample(4<<20, 0))
	}
	if e.Estimate().Source != "passive" {
		t.Fatal("fresh samples were ignored")
	}
	clock.advance(sampleMaxAge + time.Minute)
	got := e.Estimate()
	if got.Source != "conservative-default" {
		t.Fatalf("stale samples still governed the limit: %+v", got)
	}
}

// The saturation backoff is evidence about one link too. Once nothing has
// renewed it for sampleMaxAge it must stop cutting the fallback limit and stop
// being reported, including when later samples carry no RTT to recover it with.
func TestStaleSaturationVerdictExpires(t *testing.T) {
	clock := newFakeClock()
	e, _ := NewEstimator(clock, nil)
	if err := e.Observe(sample(1_000_000, 10*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		if err := e.Observe(sample(1_000_000, time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	// Just inside the window the verdict still stands.
	clock.advance(sampleMaxAge - time.Minute)
	if !e.Estimate().Saturated {
		t.Fatal("a saturation verdict inside its lifetime was dropped")
	}
	clock.advance(2 * time.Minute)
	got := e.Estimate()
	if got.Saturated || got.Source != "conservative-default" || got.BytesPerSecond != ConservativeBytesPerSecond {
		t.Fatalf("an expired saturation verdict still governs the fallback: %+v", got)
	}
	// RTT-less samples on the new link are judged on their own, unpenalised.
	for i := 0; i < 4; i++ {
		if err := e.Observe(sample(1_000_000, 0)); err != nil {
			t.Fatal(err)
		}
	}
	got = e.Estimate()
	if want := uint64(1_000_000 * HeadroomFraction); got.Saturated || got.BytesPerSecond != want {
		t.Fatalf("limit %d (saturated=%v) after the verdict expired, want the unpenalised %d", got.BytesPerSecond, got.Saturated, want)
	}
}

// The derived value is clamped into the same bounds config.ResourcePolicy
// validates, so a measurement can never produce a limit that fails to persist.
func TestEstimateStaysInsidePolicyBounds(t *testing.T) {
	e, _ := NewEstimator(newFakeClock(), nil)
	for i := 0; i < 4; i++ {
		_ = e.Observe(sample(minSampleBytes, 0))
	}
	if got := e.Estimate().BytesPerSecond; got < MinBytesPerSecond || got > MaxBytesPerSecond {
		t.Fatalf("estimate %d escaped the policy bounds", got)
	}
	if _, err := NewEstimator(nil, nil); err == nil {
		t.Error("an estimator without a clock was accepted")
	}
}

func TestMeteredStateString(t *testing.T) {
	for state, want := range map[MeteredState]string{
		MeteredNo:        "unmetered",
		MeteredYes:       "metered",
		MeteredState(99): "unknown",
	} {
		if got := state.String(); got != want {
			t.Errorf("MeteredState(%d).String() = %q, want %q", state, got, want)
		}
	}
}

func TestTrimmedPercentile(t *testing.T) {
	mk := func(rates ...uint64) []Sample {
		out := make([]Sample, len(rates))
		for i, r := range rates {
			// One second elapsed, so Bytes is the rate.
			out[i] = Sample{Bytes: r, Elapsed: time.Second}
		}
		return out
	}
	base := uint64(minSampleBytes)

	if got := trimmedPercentile(nil, 50); got != 0 {
		t.Errorf("empty samples = %v, want 0", got)
	}
	// Invalid samples are skipped, leaving nothing.
	if got := trimmedPercentile([]Sample{{Bytes: 1, Elapsed: time.Second}, {Bytes: base}}, 50); got != 0 {
		t.Errorf("only invalid samples = %v, want 0", got)
	}
	// Fewer than five samples are not trimmed; low-side nearest rank at p50
	// over 4 values picks index 2.
	if got := trimmedPercentile(mk(base*4, base, base*3, base*2), 50); got != float64(base*3) {
		t.Errorf("untrimmed p50 = %v, want %v", got, base*3)
	}
	// Five samples drop min and max: [2,3,4] with p0 -> 2.
	if got := trimmedPercentile(mk(base*100, base, base*3, base*2, base*4), 0); got != float64(base*2) {
		t.Errorf("trimmed p0 = %v, want %v", got, base*2)
	}
	// Percentile past the end clamps to the last element.
	if got := trimmedPercentile(mk(base, base*2), 100); got != float64(base*2) {
		t.Errorf("p100 = %v, want %v", got, base*2)
	}
}

// clampRate is the last line of defence between a noisy measurement and the
// validated policy bounds, so both edges and the passthrough are asserted.
func TestClampRateStaysWithinPolicyBounds(t *testing.T) {
	if got := clampRate(0); got != MinBytesPerSecond {
		t.Fatalf("clampRate(0) = %d, want floor %d", got, MinBytesPerSecond)
	}
	if got := clampRate(float64(MaxBytesPerSecond) * 4); got != MaxBytesPerSecond {
		t.Fatalf("clampRate(huge) = %d, want ceiling %d", got, MaxBytesPerSecond)
	}
	mid := float64(MinBytesPerSecond) + 1000.5
	if mid < float64(MaxBytesPerSecond) {
		if got := clampRate(mid); got != uint64(mid) {
			t.Fatalf("clampRate(%v) = %d, want truncated %d", mid, got, uint64(mid))
		}
	}
}

// Sample.BytesPerSecond is the gate every passive observation passes through;
// each rejection reason must stay a refusal, never a rate.
func TestSampleBytesPerSecondValidation(t *testing.T) {
	if r, err := (Sample{Bytes: 1 << 20, Elapsed: time.Second}).BytesPerSecond(); err != nil || r != float64(1<<20) {
		t.Fatalf("valid sample = %v, %v; want %d, nil", r, err, 1<<20)
	}
	if r, err := (Sample{Bytes: 2 << 20, Elapsed: 500 * time.Millisecond}).BytesPerSecond(); err != nil || r != float64(4<<20) {
		t.Fatalf("sub-second sample = %v, %v; want %d, nil", r, err, 4<<20)
	}
	bad := map[string]Sample{
		"zero elapsed":     {Bytes: 1 << 20, Elapsed: 0},
		"negative elapsed": {Bytes: 1 << 20, Elapsed: -time.Second},
		"too few bytes":    {Bytes: minSampleBytes - 1, Elapsed: time.Second},
		"implausibly fast": {Bytes: MaxBytesPerSecond + 1, Elapsed: time.Second},
	}
	for name, s := range bad {
		if r, err := s.BytesPerSecond(); err == nil || r != 0 {
			t.Errorf("%s: got %v, %v; want 0 and an error", name, r, err)
		}
	}
}
