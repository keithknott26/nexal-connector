package tunnel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAmbiguousOrUnsupportedDiagnosticsFailClosed(t *testing.T) {
	for name, line := range map[string]string{
		"duplicate_protocol": `{"message":"Registered tunnel connection","protocol":"http2","protocol":"quic"}`,
		"case_alias":         `{"protocol":"http2","PROTOCOL":"quic"}`,
		"unknown_protocol":   `{"protocol":"h2"}`,
		"null_protocol":      `{"protocol":null}`,
		"nonstring_protocol": `{"protocol":123}`,
		"unknown_group":      `{"keyAgreement":"P384"}`,
		"nonstring_group":    `{"curve":123}`,
		"null_group":         `{"curve":null}`,
		"malformed":          `not structured diagnostics`,
		"oversize":           strings.Repeat("x", 65537),
		"protocol_secret":    `{"message":"post-quantum disabled","protocol":"credential-do-not-echo"}`,
	} {
		t.Run(name, func(t *testing.T) {
			e := Observe(Evidence{Configured: true, Connected: true, Verified: true, Attestation: true}, []byte(line), time.Now())
			if !e.Quarantined || e.Connected || e.Verified || e.Attestation {
				t.Fatal("unsafe diagnostics failed open")
			}
			b, _ := json.Marshal(e)
			if strings.Contains(string(b), "credential-do-not-echo") {
				t.Fatal("raw diagnostic leaked into evidence")
			}
			e = Observe(e, []byte(`{"message":"Registered tunnel connection","protocol":"quic"}`), time.Now())
			if e.Connected || !e.Quarantined || e.Verified || e.Attestation {
				t.Fatal("reconnect bypassed quarantine")
			}
		})
	}
}

func TestStrictSupervisorQuarantinesLocalFixtures(t *testing.T) {
	// Only an inert shell fixture is executed: no cloudflared, credentials,
	// network connection, download, tunnel, or external spending.
	for name, line := range map[string]string{
		"downgrade": `{"message":"Registered tunnel connection","protocol":"http2"}`,
		"ambiguous": `{"protocol":"http2","protocol":"quic"}`,
		"malformed": `unstructured output`,
	} {
		t.Run(name, func(t *testing.T) {
			pin := fixture(t)
			script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'cloudflared version 2026.1.0 (test)'; exit 0; fi\nprintf '%s\\n' '" + line + "'\nexec /bin/sleep 30\n"
			if err := os.WriteFile(pin.Binary, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256([]byte(script))
			pin.SHA256 = hex.EncodeToString(sum[:])
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			var last Evidence
			err := Run(ctx, pin, "127.0.0.1:8788", filepath.Join(t.TempDir(), "private"), func(e Evidence) { last = e })
			if err == nil || ctx.Err() != nil || !last.Quarantined || last.Connected || last.Verified || last.Attestation {
				t.Fatalf("supervisor did not stop on unsafe diagnostics: %v", err)
			}
		})
	}
}

// runFixture executes an inert shell script as the "cloudflared" binary and
// returns Run's result. The script answers --version so Check passes.
func runFixture(t *testing.T, body string, ctx context.Context) (error, Evidence) {
	t.Helper()
	pin := fixture(t)
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'cloudflared version 2026.1.0 (test)'; exit 0; fi\n" + body
	if err := os.WriteFile(pin.Binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(script))
	pin.SHA256 = hex.EncodeToString(sum[:])
	var last Evidence
	err := Run(ctx, pin, "127.0.0.1:8788", filepath.Join(t.TempDir(), "private"), func(e Evidence) { last = e })
	return err, last
}

func TestRunReportsDistinctNonQuarantineExits(t *testing.T) {
	bg, cancelBg := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelBg()
	t.Run("clean_exit_is_not_success", func(t *testing.T) {
		err, last := runFixture(t, "exit 0\n", bg)
		if err == nil || !strings.Contains(err.Error(), "no automatic fallback") || last.Connected || last.Quarantined {
			t.Fatalf("clean exit must fail closed without quarantine: err=%v last=%+v", err, last)
		}
	})
	t.Run("nonzero_exit_is_unavailable", func(t *testing.T) {
		err, last := runFixture(t, "exit 3\n", bg)
		if err == nil || !strings.Contains(err.Error(), "strict tunnel unavailable") || last.Connected || last.Quarantined {
			t.Fatalf("non-zero exit must report unavailable: err=%v last=%+v", err, last)
		}
	})
	t.Run("context_cancel_is_graceful", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
		defer cancel()
		err, last := runFixture(t, "exec /bin/sleep 30\n", ctx)
		if err != nil || last.Connected || last.Quarantined {
			t.Fatalf("operator cancellation must return nil: err=%v last=%+v", err, last)
		}
	})
}

// A diagnostic line longer than the scanner's 64 KiB bound cannot be parsed, so
// the supervisor must treat it like any other unreadable diagnostic: quarantine
// and stop the process rather than keep running with diagnostics unobserved.
func TestRunQuarantinesOversizeDiagnosticLine(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err, last := runFixture(t, "head -c 70000 /dev/zero | tr '\\0' x\nexec /bin/sleep 30\n", ctx)
	if err == nil || !strings.Contains(err.Error(), "quarantined") || ctx.Err() != nil {
		t.Fatalf("oversize diagnostic must quarantine before the deadline: err=%v ctxErr=%v", err, ctx.Err())
	}
	if !last.Quarantined || last.Connected || last.Verified || last.Attestation {
		t.Fatalf("final evidence must be quarantined and unverified: %+v", last)
	}
}

// Run must surface a failing pre-launch Check without writing the effective
// config or reporting any evidence.
func TestRunRefusesInvalidPinBeforeWritingConfig(t *testing.T) {
	pin := fixture(t)
	pin.Hostname = ""
	private := t.TempDir()
	reported := false
	err := Run(context.Background(), pin, "127.0.0.1:8788", private, func(Evidence) { reported = true })
	if err == nil || !strings.Contains(err.Error(), "hostname") {
		t.Fatalf("invalid pin must fail Run: %v", err)
	}
	if reported {
		t.Fatal("no evidence may be reported before the pin validates")
	}
	if _, statErr := os.Stat(filepath.Join(private, "cloudflared-effective.json")); !os.IsNotExist(statErr) {
		t.Fatalf("effective config must not be written for an invalid pin: %v", statErr)
	}
}
