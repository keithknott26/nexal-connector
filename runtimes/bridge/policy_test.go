//go:build darwin || linux

package runtimebridge

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestLoadOwnerPolicyRejectsUnsafeFiles covers the file-level guards that run
// before any JSON parsing: the owner policy must be a private, regular,
// non-symlinked local file no larger than 64 KiB. Each case starts from a
// policy that loads successfully so only the file property under test can
// cause the rejection.
func TestLoadOwnerPolicyRejectsUnsafeFiles(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.dir, "owner.json")
	data := putJSON(t, path, f.owner)
	if _, err := LoadOwnerPolicy(path); err != nil {
		t.Fatalf("baseline owner policy rejected: %v", err)
	}
	tests := []struct {
		name  string
		setup func(t *testing.T) string
	}{
		{"missing", func(t *testing.T) string { return filepath.Join(f.dir, "absent.json") }},
		{"relative", func(t *testing.T) string { return "owner.json" }},
		{"group-readable", func(t *testing.T) string {
			p := filepath.Join(f.dir, "group.json")
			put(t, p, data, 0600)
			if err := os.Chmod(p, 0640); err != nil {
				t.Fatal(err)
			}
			return p
		}},
		{"world-readable", func(t *testing.T) string {
			p := filepath.Join(f.dir, "world.json")
			put(t, p, data, 0600)
			if err := os.Chmod(p, 0604); err != nil {
				t.Fatal(err)
			}
			return p
		}},
		{"symlink", func(t *testing.T) string {
			p := filepath.Join(f.dir, "link.json")
			if err := os.Symlink(path, p); err != nil {
				t.Fatal(err)
			}
			return p
		}},
		{"directory", func(t *testing.T) string {
			p := filepath.Join(f.dir, "dir.json")
			if err := os.Mkdir(p, 0700); err != nil {
				t.Fatal(err)
			}
			return p
		}},
		{"oversized", func(t *testing.T) string {
			// Valid JSON object padded with whitespace past the 64 KiB cap.
			p := filepath.Join(f.dir, "big.json")
			pad := bytes.Repeat([]byte(" "), 64*1024)
			put(t, p, append(append([]byte{}, data...), pad...), 0600)
			return p
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := LoadOwnerPolicy(tc.setup(t)); err != ErrPolicy {
				t.Fatalf("unsafe owner policy file accepted: err=%v", err)
			}
		})
	}
}
