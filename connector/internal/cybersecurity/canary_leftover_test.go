package cybersecurity

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Configure creates the decoy and only then saves the baseline. If it fails or
// is killed in between, the decoy is on disk with no baseline recorded. The
// exclusive create used to refuse that leftover on every later attempt, so the
// canary could never be enabled again without deleting the file by hand.
func TestConfigureRecoversFromAnUnrecordedLeftoverDecoy(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("do not touch"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, plant := range map[string]func(string) error{
		"regular file": func(decoy string) error { return os.WriteFile(decoy, []byte("half-written"), 0600) },
		"symlink":      func(decoy string) error { return os.Symlink(outside, decoy) },
	} {
		t.Run(name, func(t *testing.T) {
			c := Canary{Directory: t.TempDir()}
			// Configure(false) makes the private directory without recording a
			// baseline, which is the state an interrupted enable leaves behind.
			if err := c.Configure(false); err != nil {
				t.Fatal(err)
			}
			decoy := filepath.Join(c.Directory, "security-canary", canaryName)
			if err := plant(decoy); err != nil {
				t.Fatal(err)
			}
			if err := c.Configure(true); err != nil {
				t.Fatalf("Configure(true) over a leftover decoy: %v", err)
			}
			info, err := os.Lstat(decoy)
			if err != nil || !info.Mode().IsRegular() {
				t.Fatalf("decoy is not a fresh regular file: %v %v", info, err)
			}
			raw, err := os.ReadFile(decoy)
			if err != nil || string(raw) == "half-written" || string(raw) == "do not touch" {
				t.Fatalf("leftover content was adopted as the decoy: %q %v", raw, err)
			}
			s, err := c.Status()
			if err != nil || s.Status != "watching" || s.Baseline != digest(raw) || s.Observed != s.Baseline {
				t.Fatalf("state after recovery: %+v %v", s, err)
			}
			if err := c.Tick(context.Background(), time.Now(), func(context.Context, Event) error {
				t.Fatal("fresh decoy alerted")
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(outside); err != nil || string(got) != "do not touch" {
				t.Fatalf("file outside the canary directory was touched: %q %v", got, err)
			}
		})
	}
}

// The recovery applies only while no baseline exists. Once a decoy is recorded,
// re-enabling must keep it and its evidence rather than quietly replacing it.
func TestConfigureKeepsARecordedDecoy(t *testing.T) {
	c := Canary{Directory: t.TempDir()}
	if err := c.Configure(true); err != nil {
		t.Fatal(err)
	}
	decoy := filepath.Join(c.Directory, "security-canary", canaryName)
	if err := os.WriteFile(decoy, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.Configure(false); err != nil {
		t.Fatal(err)
	}
	if err := c.Configure(true); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(decoy); err != nil || string(raw) != "tampered" {
		t.Fatalf("recorded decoy was replaced: %q %v", raw, err)
	}
	reported := 0
	if err := c.Tick(context.Background(), time.Now(), func(context.Context, Event) error { reported++; return nil }); err != nil || reported != 1 {
		t.Fatalf("tampering was not reported after re-enabling: %d %v", reported, err)
	}
}
