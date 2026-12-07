package bandwidth

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeServer accepts one connection, reads the 4-byte length request, then runs serve.
// It returns the listening port and a channel yielding the requested length.
func fakeServer(t *testing.T, serve func(net.Conn)) (int, <-chan uint32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	requested := make(chan uint32, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var buf [4]byte
		if _, err := io.ReadFull(conn, buf[:]); err != nil {
			return
		}
		requested <- binary.BigEndian.Uint32(buf[:])
		serve(conn)
	}()
	return ln.Addr().(*net.TCPAddr).Port, requested
}

func TestMeasureOnTruncatedStreamReportsProgress(t *testing.T) {
	port, _ := fakeServer(t, func(c net.Conn) { _, _ = c.Write(make([]byte, 10)) })
	_, _, err := MeasureOn(context.Background(), "127.0.0.1", port, 1000)
	if err == nil || !strings.Contains(err.Error(), "got 10/1000") {
		t.Fatalf("want read error with progress 10/1000, got %v", err)
	}
}

func TestMeasureOnDefaultsNonPositivePayloadAndRejectsOversize(t *testing.T) {
	port, requested := fakeServer(t, func(c net.Conn) {})
	// The fake server closes without sending, so the call fails, but the request
	// it sent must carry the default size.
	_, _, _ = MeasureOn(context.Background(), "127.0.0.1", port, 0)
	if got := <-requested; got != uint32(DefaultPayloadBytes) {
		t.Fatalf("requested %d, want default %d", got, DefaultPayloadBytes)
	}
	if _, _, err := MeasureOn(context.Background(), "127.0.0.1", port, MaxPayloadBytes+1); err == nil {
		t.Fatal("oversize payload accepted")
	}
}

func TestMeasureOnDialFailureIsWrapped(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close() // nothing listens on this port now
	_, _, err = MeasureOn(context.Background(), "127.0.0.1", port, 100)
	if err == nil || !strings.Contains(err.Error(), "bandwidth test dial") {
		t.Fatalf("want wrapped dial error for port %s, got %v", strconv.Itoa(port), err)
	}
}

// A peer that accepts the request and then sends nothing must not hold the caller past its
// context: the read is unblocked when ctx ends and the error names the cancellation.
func TestMeasureOnStopsWhenContextEndsMidTransfer(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	port, requested := fakeServer(t, func(c net.Conn) {
		_, _ = c.Write(make([]byte, 10))
		<-release // stall with the connection open
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-requested // the request arrived, so the client is in its read loop
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	type outcome struct {
		err     error
		elapsed time.Duration
	}
	done := make(chan outcome, 1)
	start := time.Now()
	go func() {
		_, _, err := MeasureOn(ctx, "127.0.0.1", port, 1000)
		done <- outcome{err, time.Since(start)}
	}()
	select {
	case got := <-done:
		if !errors.Is(got.err, context.Canceled) {
			t.Fatalf("want context.Canceled, got %v", got.err)
		}
		if !strings.Contains(got.err.Error(), "/1000)") {
			t.Fatalf("error lost the progress detail: %v", got.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("MeasureOn kept reading after its context was cancelled")
	}
}
