package config

import (
	"os"
	"path/filepath"
	"testing"
)

// AtomicPrivate must refuse a relative path and a parent directory others can
// read, and must never leave its temporary file behind in the private directory.
func TestAtomicPrivateRefusalsAndTempCleanup(t *testing.T) {
	if err := AtomicPrivate(filepath.Join("relative", "config.json"), []byte("x")); err == nil {
		t.Fatal("relative private path accepted")
	}

	loose := filepath.Join(t.TempDir(), "loose")
	if err := os.Mkdir(loose, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(loose, 0755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(loose, "config.json")
	if err := AtomicPrivate(target, []byte("x")); err == nil {
		t.Fatal("write into a group/world-readable directory accepted")
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("refused write still created the file: %v", err)
	}

	dir := filepath.Join(t.TempDir(), "private")
	path := filepath.Join(dir, "config.json")
	for _, body := range []string{"first", "second"} {
		if err := AtomicPrivate(path, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	// A loose existing file is refused; the refusal must not strand a temp file either.
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if err := AtomicPrivate(path, []byte("third")); err == nil {
		t.Fatal("overwrite of a loose-mode file accepted")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.json" {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("private directory holds %v, want only config.json", names)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "second" {
		t.Fatalf("refused overwrite changed the file: %q %v", b, err)
	}
}
