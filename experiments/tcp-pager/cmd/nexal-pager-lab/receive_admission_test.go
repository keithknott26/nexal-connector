package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// receive must admit the transferred bundle's manifest before it asks the
// operator for the donor fingerprint: a bundle that will be refused anyway
// should never prompt, and must not leave a receiver directory behind. Stdin
// is closed so a regression that prompts first surfaces as the
// "interactive input unavailable" error instead of the manifest refusal.
func TestRunReceiveRefusesBundleBeforePromptingForFingerprint(t *testing.T) {
	state, _ := prepareLoopbackState(t)
	closed, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer closed.Close()
	saved := os.Stdin
	os.Stdin = closed
	t.Cleanup(func() { os.Stdin = saved })

	for _, tc := range []struct {
		name, bundle, want string
	}{
		// A loopback bundle is development-only and needs --loopback-test, the
		// same rule serve applies to the donor state.
		{"loopback bundle without flag", filepath.Join(state, "client"), "refuses loopback"},
		{"missing bundle", filepath.Join(t.TempDir(), "absent"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "receiver")
			err := runWith(t, "receive", "--bundle", tc.bundle, "--portable-only", "--output", output)
			if err == nil {
				t.Fatal("receive accepted an inadmissible bundle")
			}
			if strings.Contains(err.Error(), "interactive input") || strings.Contains(err.Error(), "fingerprint") {
				t.Fatalf("prompted for the fingerprint before admitting the bundle: %v", err)
			}
			if tc.want != "" && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err %v, want containing %q", err, tc.want)
			}
			if _, statErr := os.Lstat(output); !os.IsNotExist(statErr) {
				t.Fatalf("receiver output created for a refused bundle (%v)", statErr)
			}
		})
	}
}
