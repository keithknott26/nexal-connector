package tunnel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nexal/connector/internal/config"
)

// withVersionScript swaps the fixture binary for a script whose --version
// behaviour is given, re-pinning its digest so Validate still passes and Check
// reaches the version probe itself.
func withVersionScript(t *testing.T, body string) config.Tunnel {
	t.Helper()
	pin := fixture(t)
	b := []byte("#!/bin/sh\n" + body + "\n")
	pin.Binary = filepath.Join(t.TempDir(), "cloudflared")
	if err := os.WriteFile(pin.Binary, b, 0700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	pin.SHA256 = hex.EncodeToString(sum[:])
	if err := Validate(pin, "127.0.0.1:8788"); err != nil {
		t.Fatalf("fixture must pass Validate: %v", err)
	}
	return pin
}

func TestCheckAcceptsBareVersionLine(t *testing.T) {
	pin := withVersionScript(t, "echo 'cloudflared version 2026.1.0'")
	e, err := Check(context.Background(), pin, "127.0.0.1:8788")
	if err != nil || !e.Configured || e.Verified || e.Attestation {
		t.Fatalf("%+v %v", e, err)
	}
}

func TestCheckRejectsVersionProbeFailuresAndMismatches(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"non-zero exit":      {"echo 'cloudflared version 2026.1.0 (x)'; exit 1", "version check failed"},
		"oversized output":   {"i=0; while [ $i -lt 200 ]; do echo 'cloudflared version 2026.1.0 padding padding padding'; i=$((i+1)); done", "version check failed"},
		"other version":      {"echo 'cloudflared version 2026.2.0 (x)'", "differs from pin"},
		"lookalike prefix":   {"echo 'cloudflared version 2026.1.01 (x)'", "differs from pin"},
		"missing product":    {"echo '2026.1.0'", "differs from pin"},
		"no output":          {"exit 0", "differs from pin"},
		"version on stderr":  {"echo 'cloudflared version 2026.1.0' >&2", "differs from pin"},
		"leading other text": {"echo 'fake cloudflared version 2026.1.0'", "differs from pin"},
	} {
		t.Run(name, func(t *testing.T) {
			pin := withVersionScript(t, tc.body)
			e, err := Check(context.Background(), pin, "127.0.0.1:8788")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err %v, want %q", err, tc.want)
			}
			if e.Configured || e.Verified || e.Attestation {
				t.Fatalf("failed check still promoted evidence: %+v", e)
			}
			if e.Version != pin.Version || e.SHA256 != pin.SHA256 {
				t.Fatalf("evidence lost the pin record: %+v", e)
			}
		})
	}
}

func TestCheckSurfacesValidateErrorBeforeRunningBinary(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	pin := withVersionScript(t, "touch '"+marker+"'; echo 'cloudflared version 2026.1.0'")
	pin.Hostname = ""
	if e, err := Check(context.Background(), pin, "127.0.0.1:8788"); err == nil || e.Configured {
		t.Fatalf("invalid pin accepted: %+v %v", e, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("binary executed before validation passed")
	}
}
