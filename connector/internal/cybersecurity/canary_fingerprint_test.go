package cybersecurity

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// canaryFingerprint must classify a replaced decoy as "unsafe" without
// reading an unbounded file or blocking on a FIFO, and must still hash a
// regular decoy right at the 4096-byte limit.
func TestCanaryFingerprintClassifiesReplacedDecoys(t *testing.T) {
	atLimit := make([]byte, 4096)
	for i := range atLimit {
		atLimit[i] = byte(i)
	}
	sum := sha256.Sum256(atLimit)
	cases := map[string]struct {
		plant func(path string) error
		want  string
	}{
		"missing":   {func(string) error { return nil }, "missing"},
		"at limit":  {func(p string) error { return os.WriteFile(p, atLimit, 0600) }, hex.EncodeToString(sum[:])},
		"oversize":  {func(p string) error { return os.WriteFile(p, make([]byte, 4097), 0600) }, "unsafe"},
		"directory": {func(p string) error { return os.Mkdir(p, 0700) }, "unsafe"},
		"fifo":      {func(p string) error { return syscall.Mkfifo(p, 0600) }, "unsafe"},
		"symlink":   {func(p string) error { return os.Symlink(filepath.Join(filepath.Dir(p), "elsewhere"), p) }, "unsafe"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := tc.plant(filepath.Join(dir, canaryName)); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if got := canaryFingerprint(root); got != tc.want {
				t.Fatalf("fingerprint = %q, want %q", got, tc.want)
			}
		})
	}
}
