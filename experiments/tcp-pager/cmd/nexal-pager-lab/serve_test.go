package main

import (
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nexal/experiments/tcp-pager/lab"
)

// prepareLoopbackState writes donor state for a free loopback port and returns
// the state directory and its endpoint. The probe listener is closed before
// return, so the port is free (barring a racing process) for serve to bind.
func prepareLoopbackState(t *testing.T) (string, string) {
	t.Helper()
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("probe listen: %v", err)
	}
	endpoint := probe.Addr().String()
	probe.Close()
	state := filepath.Join(t.TempDir(), "donor")
	if _, err := lab.Prepare(state, endpoint, true); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	return state, endpoint
}

// A loopback donor is development-only: serve must refuse its state unless the
// operator repeats --loopback-test, and must do so before binding the port.
func TestRunServeRefusesLoopbackStateWithoutFlag(t *testing.T) {
	state, endpoint := prepareLoopbackState(t)
	err := runWith(t, "serve", "--state", state, "--lifetime", "1s")
	if err == nil || !strings.Contains(err.Error(), "refuses loopback") {
		t.Fatalf("err %v, want loopback refusal", err)
	}
	ln, err := net.Listen("tcp", endpoint)
	if err != nil {
		t.Fatalf("serve left %s bound after refusing: %v", endpoint, err)
	}
	ln.Close()
}

// A port already in use is reported as a bind failure; serve never tries to
// take it over.
func TestRunServeReportsBusyEndpoint(t *testing.T) {
	state, endpoint := prepareLoopbackState(t)
	held, err := net.Listen("tcp", endpoint)
	if err != nil {
		t.Skipf("could not hold %s: %v", endpoint, err)
	}
	defer held.Close()
	err = runWith(t, "serve", "--state", state, "--loopback-test", "--lifetime", "1s")
	if err == nil || !strings.Contains(err.Error(), "bind failed") {
		t.Fatalf("err %v, want bind failure", err)
	}
}

// With nothing connecting, serve binds the manifest endpoint, stops cleanly
// when --lifetime expires and releases the port.
func TestRunServeStopsCleanlyAtLifetime(t *testing.T) {
	state, endpoint := prepareLoopbackState(t)
	start := time.Now()
	if err := runWith(t, "serve", "--state", state, "--loopback-test", "--lifetime", "1s"); err != nil {
		t.Fatalf("serve: %v", err)
	}
	if elapsed := time.Since(start); elapsed < time.Second || elapsed > 10*time.Second {
		t.Fatalf("serve ran %s, want about the 1s lifetime", elapsed)
	}
	ln, err := net.Listen("tcp", endpoint)
	if err != nil {
		t.Fatalf("serve did not release %s: %v", endpoint, err)
	}
	ln.Close()
}
