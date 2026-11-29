package main

import (
	"context"
	"os"
	"testing"

	"nexal/connector/internal/config"
)

// When the coordinator is unreachable, createPairV2 must fail without printing
// a success document (no QR, no session) while the freshly derived device
// fingerprint stays persisted so a retry reuses the same identity.
func TestCreatePairV2UnreachableCoordinatorPrintsNothingAndKeepsFingerprint(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	secretsDir := t.TempDir()
	if err := os.Chmod(secretsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NEXAL_SECRETS_DIR", secretsDir)
	path := savedUnenrolledConfig(t) // coordinator http://127.0.0.1:1 refuses connections

	var err error
	out := captureStdout(t, func() { err = createPairV2(context.Background(), path) })
	if err == nil {
		t.Fatal("createPairV2 succeeded against an unreachable coordinator")
	}
	if out != "" {
		t.Fatalf("failed create must not print output: %q", out)
	}
	cfg, lerr := config.Load(path)
	if lerr != nil {
		t.Fatal(lerr)
	}
	if cfg.Discovery == nil || cfg.Discovery.DeviceFingerprint == "" {
		t.Fatalf("device fingerprint not persisted: %+v", cfg.Discovery)
	}
}
