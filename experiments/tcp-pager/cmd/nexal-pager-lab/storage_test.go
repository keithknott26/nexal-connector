package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// labBase mirrors root()'s per-OS location under the given home directory.
func labBase(home string) string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "neXal Pager Lab")
	}
	return filepath.Join(home, ".nexal-pager-lab")
}

func TestRootCreatesPrivateStorage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	base, err := root()
	if err != nil {
		t.Fatal(err)
	}
	if base != labBase(home) {
		t.Fatalf("root %q, want %q", base, labBase(home))
	}
	fi, err := os.Lstat(base)
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 {
		t.Fatalf("storage not a private directory: %v %v", fi, err)
	}
	// A second call reuses the existing private directory.
	if again, err := root(); err != nil || again != base {
		t.Fatalf("second root: %q %v", again, err)
	}
}

func TestRootRefusesSharedOrSymlinkedStorage(t *testing.T) {
	t.Run("group/world-accessible directory", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		base := labBase(home)
		if err := os.MkdirAll(base, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(base, 0755); err != nil {
			t.Fatal(err)
		}
		if _, err := root(); err == nil || !strings.Contains(err.Error(), "private directory") {
			t.Fatalf("shared storage accepted: %v", err)
		}
	})
	t.Run("symlink to a private directory", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		target := filepath.Join(t.TempDir(), "elsewhere")
		if err := os.Mkdir(target, 0700); err != nil {
			t.Fatal(err)
		}
		base := labBase(home)
		if err := os.MkdirAll(filepath.Dir(base), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, base); err != nil {
			t.Fatal(err)
		}
		if _, err := root(); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("symlinked storage accepted: %v", err)
		}
	})
}

// destination reserves a fresh private parent per run but leaves the returned
// path itself nonexistent, so the writer can still refuse to overwrite it.
func TestDestinationReservesFreshNonexistentPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	first, err := destination("donor-")
	if err != nil {
		t.Fatal(err)
	}
	second, err := destination("donor-")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{first, second} {
		if filepath.Base(p) != "run" || filepath.Dir(filepath.Dir(p)) != labBase(home) {
			t.Fatalf("unexpected destination %q", p)
		}
		if !strings.HasPrefix(filepath.Base(filepath.Dir(p)), "donor-") {
			t.Fatalf("prefix not applied: %q", p)
		}
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("destination %q already exists: %v", p, err)
		}
		fi, err := os.Lstat(filepath.Dir(p))
		if err != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 {
			t.Fatalf("parent of %q not private: %v %v", p, fi, err)
		}
	}
	if filepath.Dir(first) == filepath.Dir(second) {
		t.Fatalf("destinations share a parent: %q", first)
	}
}

func TestDestinationFailsWhenStorageIsShared(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	base := labBase(home)
	if err := os.MkdirAll(base, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(base, 0750); err != nil {
		t.Fatal(err)
	}
	if p, err := destination("receiver-"); err == nil {
		t.Fatalf("destination %q reserved under shared storage", p)
	}
	entries, err := os.ReadDir(base)
	if err != nil || len(entries) != 0 {
		t.Fatalf("shared storage was written to: %v %v", entries, err)
	}
}

// root() must fail rather than fall back to some other location when the home
// directory is missing or unusable, and destination() must surface that failure
// instead of reserving a path anywhere else.
func TestRootAndDestinationFailWithoutUsableHome(t *testing.T) {
	t.Run("HOME unset", func(t *testing.T) {
		t.Setenv("HOME", "")
		if base, err := root(); err == nil {
			t.Fatalf("root %q accepted without a home directory", base)
		}
		if p, err := destination("donor-"); err == nil {
			t.Fatalf("destination %q reserved without a home directory", p)
		}
	})
	t.Run("HOME is a regular file", func(t *testing.T) {
		// A file where the home directory should be makes MkdirAll fail with
		// ENOTDIR, which holds even when the tests run as root.
		home := filepath.Join(t.TempDir(), "home")
		if err := os.WriteFile(home, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOME", home)
		if base, err := root(); err == nil {
			t.Fatalf("root %q accepted under a non-directory home", base)
		}
		if p, err := destination("receiver-"); err == nil {
			t.Fatalf("destination %q reserved under a non-directory home", p)
		}
		if b, err := os.ReadFile(home); err != nil || string(b) != "x" {
			t.Fatalf("home file was modified: %q %v", b, err)
		}
	})
}
