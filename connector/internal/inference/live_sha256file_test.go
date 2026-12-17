package inference

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// sha256File is what the runtime probe uses to pin the interpreter and every
// runtime source file, so its size bound must be exact: a file of exactly
// limit bytes is hashed, one byte more is refused rather than hashed as a
// truncated prefix that could then match a pinned digest.
func TestSha256FileHashesUpToTheLimitAndRefusesBeyondIt(t *testing.T) {
	dir := t.TempDir()
	const limit = 16
	exact := bytes.Repeat([]byte("a"), limit)
	path := filepath.Join(dir, "exact")
	if err := os.WriteFile(path, exact, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(exact)
	if got, err := sha256File(path, limit); err != nil || got != hex.EncodeToString(sum[:]) {
		t.Fatalf("file at the limit: got %q, %v", got, err)
	}

	over := filepath.Join(dir, "over")
	if err := os.WriteFile(over, append(exact, 'a'), 0o600); err != nil {
		t.Fatal(err)
	}
	// The first limit bytes of "over" hash to the same digest as "exact"; a
	// truncating implementation would return it here.
	if got, err := sha256File(over, limit); err == nil || got != "" {
		t.Fatalf("file one byte past the limit was hashed: %q, %v", got, err)
	}

	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	emptySum := sha256.Sum256(nil)
	if got, err := sha256File(empty, limit); err != nil || got != hex.EncodeToString(emptySum[:]) {
		t.Fatalf("empty file: got %q, %v", got, err)
	}
}

func TestSha256FileRefusesMissingFilesAndDirectories(t *testing.T) {
	dir := t.TempDir()
	if got, err := sha256File(filepath.Join(dir, "missing"), 1024); err == nil || got != "" {
		t.Fatalf("missing file: got %q, %v", got, err)
	}
	// A directory opens on Unix but cannot be read as a stream.
	if got, err := sha256File(dir, 1024); err == nil || got != "" {
		t.Fatalf("directory: got %q, %v", got, err)
	}
}
