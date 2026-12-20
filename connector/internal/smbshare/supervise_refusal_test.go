package smbshare

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A relative private directory is refused before anything is checked or
// written, and the refusal still zeroes the one-time credential.
func TestRunRefusesARelativePrivateDirectoryAndZeroesTheCredential(t *testing.T) {
	f := fixture(t, "waiting for connections")
	password := NewPassword([]byte("A1B2C3"))
	err := Run(context.Background(), f.pin, f.share, "relative/private",
		Options{Password: password, Probe: healthy, FreeSpace: plenty})
	if err == nil || !strings.Contains(err.Error(), "absolute private directory") {
		t.Fatalf("accepted a relative private directory: %v", err)
	}
	if !password.Zeroed() {
		t.Fatal("a refused start left the share credential unzeroed")
	}
	if _, err := os.Lstat(f.record); err == nil {
		t.Fatal("smbpasswd ran for a refused start")
	}
}

// An unsafe share is refused after the pin check but before any state is
// written or smbpasswd runs, and the credential is zeroed.
func TestRunRefusesAnInvalidShareAndZeroesTheCredential(t *testing.T) {
	f := fixture(t, "waiting for connections")
	f.share.Name = "bad name with spaces"
	privateDir := filepath.Join(t.TempDir(), "private")
	password := NewPassword([]byte("A1B2C3"))
	err := Run(context.Background(), f.pin, f.share, privateDir,
		Options{Password: password, Probe: healthy, FreeSpace: plenty})
	if err == nil || !strings.Contains(err.Error(), "share name") {
		t.Fatalf("served an invalid share: %v", err)
	}
	if !password.Zeroed() {
		t.Fatal("a refused start left the share credential unzeroed")
	}
	if _, err := os.Lstat(f.record); err == nil {
		t.Fatal("smbpasswd ran for a refused start")
	}
	if _, err := os.Lstat(ConfPath(privateDir)); err == nil {
		t.Fatal("a refused start wrote a generated smb.conf")
	}
}
