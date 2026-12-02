package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"nexal/connector/internal/client"
	"nexal/connector/internal/config"
)

type ackFixture struct{ err error }

func (a ackFixture) AcknowledgeEnrollmentCredentials(context.Context, string) error { return a.err }

func TestAcknowledgementNeverReinterpretsFailureAsSuccess(t *testing.T) {
	for _, err := range []error{errors.New("network unavailable"), &client.StatusError{Status: http.StatusUnauthorized}, &client.StatusError{Status: http.StatusConflict}, &client.StatusError{Status: http.StatusInternalServerError}} {
		if acknowledgePersistedCredentials(context.Background(), ackFixture{err: err}, "session") == nil {
			t.Fatalf("unconfirmed ACK treated as success: %v", err)
		}
	}
}

func TestCrashRecoveryRequiresMatchingDurableSession(t *testing.T) {
	const session = "123e4567-e89b-12d3-a456-426614174000"
	cfg := config.Config{HostID: "host_1", Enrollment: &config.EnrollmentState{SchemaVersion: 2, SessionID: session, Status: "paired"}}
	if !persistedEnrollment(cfg, session) {
		t.Fatal("durable paired marker not recognized")
	}
	cfg.Enrollment.SessionID = "223e4567-e89b-12d3-a456-426614174000"
	if persistedEnrollment(cfg, session) {
		t.Fatal("another session authorized ACK recovery")
	}
	cfg.Enrollment.SessionID = session
	cfg.HostID = ""
	if persistedEnrollment(cfg, session) {
		t.Fatal("incomplete local persistence authorized ACK recovery")
	}
}

func TestRecoveredStatusContainsNoCredentialMaterial(t *testing.T) {
	cfg := config.Config{HostID: "host_1", Enrollment: &config.EnrollmentState{SchemaVersion: 2, SessionID: "s", Status: "paired", AccountID: "a", NetworkID: "n", DeviceID: "d", PairedAt: "p", ExpiresAt: "e"}}
	got := enrollmentStatusFromConfig(cfg, "s")
	if got.Credential != "" || got.HostCredential != "" || got.Status != "paired" || got.ExpiresAt != "e" {
		t.Fatalf("unsafe recovered status: %#v", got)
	}
}

func TestV2EnrollmentSupersedesStaleCloudflaredConfiguration(t *testing.T) {
	legacy := &config.Tunnel{TokenFile: "/obsolete/token"}
	if !shouldRunLegacyTunnel(config.Config{Tunnel: legacy}) {
		t.Fatal("a legacy-only configuration unexpectedly lost its tunnel")
	}
	if shouldRunLegacyTunnel(config.Config{Tunnel: legacy, Enrollment: &config.EnrollmentState{SchemaVersion: 2, Status: "joining"}}) {
		t.Fatal("stale cloudflared configuration can still abort a v2 mesh connector")
	}
}

func TestMeshReconnectedGivesUpOnCancelAndExpiredWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if meshReconnected(ctx, time.Minute) {
		t.Fatal("a cancelled context must not report the mesh as reconnected")
	}
	if meshReconnected(context.Background(), 0) {
		t.Fatal("an expired wait without a connected runtime must not report reconnected")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("meshReconnected did not return promptly: %v", time.Since(start))
	}
}

func TestPairV2CommandRequiresExactlyOneMode(t *testing.T) {
	missing := []string{"--config", "/private/tmp/nonexistent-nexal-test-config.json"}
	cases := [][]string{
		nil,
		{"--create", "--leave"},
		{"--rejoin", "--rekey"},
		{"--status", "abc", "--cancel", "def"},
		{"--reset-local", "--create", "--rekey"},
	}
	for _, c := range cases {
		err := pairV2Command(context.Background(), append(append([]string{}, c...), missing...))
		if err == nil || !strings.Contains(err.Error(), "pair-v2 requires exactly one of") {
			t.Fatalf("args %v: want mode-count error, got %v", c, err)
		}
	}
}

func TestRejoinAndRekeyReportNotEnrolledWithoutTouchingTheRuntime(t *testing.T) {
	// A config with no enrollment (or one that is not joining/paired) must be
	// left alone: rekey must not bring the secure network down for a Mac that
	// has nothing to rejoin.
	path := bundleTestConfig(t, "host_1")
	for name, run := range map[string]func(context.Context, string) error{"rejoin": rejoinPairV2, "rekey": rekeyPairV2} {
		var err error
		out := captureStdout(t, func() { err = run(context.Background(), path) })
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(out, `"not_enrolled"`) || strings.Contains(out, `"rekeyed":true`) || strings.Contains(out, `"rejoined":true`) {
			t.Fatalf("%s: unexpected output %q", name, out)
		}
	}
}
