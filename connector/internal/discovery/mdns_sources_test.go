package discovery

import (
	"errors"
	"net/netip"
	"testing"
	"time"
)

func sourceN(i int) netip.AddrPort {
	return netip.AddrPortFrom(netip.AddrFrom4([4]byte{10, 0, byte(i / 256), byte(i % 256)}), 5353)
}

// A responder that has answered maxTrackedSources different sources must still
// answer a new one once those sources have gone quiet. The table used to keep
// every source for the life of the process, so the 257th Mac to browse was
// never answered.
func TestResponderAnswersANewSourceAfterTheTableFilled(t *testing.T) {
	now := time.Unix(1700000000, 0)
	r, err := NewResponder(sampleAdvertisement(), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	query := queryPacket(t)
	for i := range maxTrackedSources {
		now = now.Add(time.Second) // slow enough that the global limiter never refuses
		if _, err := r.Respond(query, sourceN(i)); err != nil {
			t.Fatalf("source %d refused while the table was filling: %v", i, err)
		}
	}
	if len(r.perSource) != maxTrackedSources {
		t.Fatalf("tracked %d sources, want %d", len(r.perSource), maxTrackedSources)
	}
	now = now.Add(time.Second)
	if _, err := r.Respond(query, sourceN(maxTrackedSources)); err != nil {
		t.Fatalf("a new source was refused after the earlier ones went quiet: %v", err)
	}
	if len(r.perSource) >= maxTrackedSources {
		t.Fatalf("idle sources were not forgotten: %d tracked", len(r.perSource))
	}
}

// Forgetting must never hand a source more replies than its bucket allows, and
// a table full of sources that are all still spending tokens stays closed.
func TestResponderKeepsSourcesThatAreStillSpending(t *testing.T) {
	now := time.Unix(1700000000, 0)
	r, err := NewResponder(sampleAdvertisement(), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	// Fill the table directly with buckets that have one token spent just now.
	for i := range maxTrackedSources {
		r.perSource[sourceN(i).Addr()] = &bucket{capacity: 3, refill: time.Second, tokens: 2, updated: now}
	}
	query := queryPacket(t)
	if _, err := r.Respond(query, sourceN(maxTrackedSources)); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("a full table of busy sources answered a new source: err = %v", err)
	}
	if len(r.perSource) != maxTrackedSources {
		t.Fatalf("busy sources were forgotten: %d tracked, want %d", len(r.perSource), maxTrackedSources)
	}
	// One second later each bucket has earned its token back and may be dropped.
	now = now.Add(time.Second)
	if _, err := r.Respond(query, sourceN(maxTrackedSources)); err != nil {
		t.Fatalf("a new source was refused after the buckets refilled: %v", err)
	}
}

func TestBucketFull(t *testing.T) {
	start := time.Unix(1700000000, 0)
	cases := []struct {
		name   string
		tokens int
		after  time.Duration
		want   bool
	}{
		{"untouched", 3, 0, true},
		{"one spent, no time", 2, 0, false},
		{"one spent, almost refilled", 2, time.Second - time.Nanosecond, false},
		{"one spent, refilled", 2, time.Second, true},
		{"empty, two earned", 0, 2 * time.Second, false},
		{"empty, three earned", 0, 3 * time.Second, true},
		{"clock went backwards", 2, -time.Hour, false},
	}
	for _, tc := range cases {
		b := &bucket{capacity: 3, refill: time.Second, tokens: tc.tokens, updated: start}
		if got := b.full(start.Add(tc.after)); got != tc.want {
			t.Errorf("%s: full = %v, want %v", tc.name, got, tc.want)
		}
		// full must agree with what take would then find: a full bucket lets
		// exactly capacity takes through at that instant.
		if tc.want {
			at, taken := start.Add(tc.after), 0
			for b.take(at) {
				taken++
			}
			if taken != b.capacity {
				t.Errorf("%s: a bucket reported full allowed %d takes, want %d", tc.name, taken, b.capacity)
			}
		}
	}
}
