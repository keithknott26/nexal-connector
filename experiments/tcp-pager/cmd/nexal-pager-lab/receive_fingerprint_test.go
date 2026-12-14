package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nexal/experiments/tcp-pager/lab"
)

// The fingerprint typed on the receiver is the only check that ties a
// transferred bundle to the donor terminal the operator actually saw. A
// mismatch must stop receive before it creates receiver state or dials.
func TestRunReceiveRefusesFingerprintMismatchBeforeConnecting(t *testing.T) {
	state := filepath.Join(t.TempDir(), "donor")
	m, err := lab.Prepare(state, "127.0.0.1:9443", true)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	bundle := filepath.Join(state, "client")
	output := filepath.Join(t.TempDir(), "receiver")
	for _, wrong := range []string{
		strings.Repeat("0", 64),
		strings.ToUpper(m.CAFingerprint),
		m.CAFingerprint + " ",
		m.CAFingerprint[:63],
	} {
		if wrong == m.CAFingerprint {
			continue
		}
		err := runWith(t, "receive", "--bundle", bundle, "--ca-fingerprint", wrong,
			"--loopback-test", "--portable-only", "--output", output)
		if err == nil || !strings.Contains(err.Error(), "fingerprint mismatch; no connection attempted") {
			t.Fatalf("fingerprint %q: err %v", wrong, err)
		}
		if _, statErr := os.Lstat(output); !os.IsNotExist(statErr) {
			t.Fatalf("fingerprint %q: receiver output created before the check (%v)", wrong, statErr)
		}
	}
}
