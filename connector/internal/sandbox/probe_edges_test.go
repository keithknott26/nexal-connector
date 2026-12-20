package sandbox

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

// pipeDial returns a dialFunc whose every connection is served by serve on the
// far end of an in-memory pipe.
func pipeDial(serve func(net.Conn)) dialFunc {
	return func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			serve(server)
		}()
		return client, nil
	}
}

// A corrupted echo leaves the ping stream unsynchronized, so probePings must stop
// there and report only the frames that came back intact; the rest count as lost.
func TestProbePingsStopsAtFirstCorruptedEcho(t *testing.T) {
	dial := pipeDial(func(c net.Conn) {
		var mode [1]byte
		if _, err := io.ReadFull(c, mode[:]); err != nil || mode[0] != probeModePing {
			return
		}
		var frame [8]byte
		for i := 0; ; i++ {
			if _, err := io.ReadFull(c, frame[:]); err != nil {
				return
			}
			if i == 2 {
				frame[7] ^= 0xff
			}
			if _, err := c.Write(frame[:]); err != nil {
				return
			}
		}
	})
	samples, err := probePings(context.Background(), dial, "peer:1", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(samples) != 2 {
		t.Fatalf("got %d samples, want 2 (stop at the corrupted third echo)", len(samples))
	}
	if rtt := ComputeRTT(5, samples); rtt.Received != 2 || rtt.Sent != 5 {
		t.Fatalf("RTT = %+v, want 2 of 5 received", rtt)
	}
}

// An already-cancelled context sends no ping frames at all.
func TestProbePingsHonoursCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dial := pipeDial(func(c net.Conn) { _, _ = io.Copy(io.Discard, c) })
	samples, err := probePings(ctx, dial, "peer:1", 5)
	if err != nil || len(samples) != 0 {
		t.Fatalf("samples=%d err=%v, want none and no error", len(samples), err)
	}
}

func TestProbeRefusesInvalidAddressAndUnreachablePeer(t *testing.T) {
	cache := NewLinkCache(nil)
	dialed := false
	p := &Prober{Pings: 3, Cache: cache, Dial: func(context.Context, string, string) (net.Conn, error) {
		dialed = true
		return nil, errors.New("connection refused")
	}}
	if _, err := p.Probe(context.Background(), "not-an-ip", true); err == nil || err.Error() != "invalid peer address" {
		t.Fatalf("invalid address: err = %v", err)
	}
	if dialed {
		t.Fatal("an invalid address must be refused before dialing")
	}
	if _, err := p.Probe(context.Background(), "100.64.0.9", true); err == nil || err.Error() != "cannot reach peer for link probe" {
		t.Fatalf("unreachable peer: err = %v", err)
	}
	if _, ok := cache.Get("100.64.0.9"); ok {
		t.Fatal("a failed probe must not be cached")
	}
}

// A peer that accepts the connection but echoes nothing is a failed probe, not a
// zero-RTT success, and must not reach the cache or the bandwidth phases.
func TestProbeFailsWhenPeerAnswersNoPings(t *testing.T) {
	cache := NewLinkCache(nil)
	modes := make(chan byte, 4)
	silent := pipeDial(func(c net.Conn) {
		var mode [1]byte
		if _, err := io.ReadFull(c, mode[:]); err == nil {
			modes <- mode[0]
		}
	})
	dials := 0
	p := &Prober{Pings: 3, Cache: cache, Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		dials++
		return silent(ctx, network, addr)
	}}
	_, err := p.Probe(context.Background(), "100.64.0.9", true)
	if err == nil || err.Error() != "peer did not answer link probe" {
		t.Fatalf("err = %v", err)
	}
	if _, ok := cache.Get("100.64.0.9"); ok {
		t.Fatal("a failed probe must not be cached")
	}
	if dials != 1 {
		t.Fatalf("dialed %d times, want only the ping phase", dials)
	}
	select {
	case m := <-modes:
		if m != probeModePing {
			t.Fatalf("mode = %q, want ping", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("peer never saw the ping mode byte")
	}
}
