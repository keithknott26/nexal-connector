//go:build darwin || linux

package runtimebridge

import (
	"os"
	"path/filepath"
	"testing"
)

// checkLocalDirectory guards the runtime-file directories that verifyPolicy
// walks. Each rejection is a distinct way an attacker-influenced path could
// substitute a different tree for the pinned one, so each is exercised
// directly rather than only through the full policy fixture.
func TestCheckLocalDirectory(t *testing.T) {
	// t.TempDir can sit behind a symlink (/var -> /private/var on macOS), and a
	// non-canonical path is itself a rejection, so resolve it first.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "pkg")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := checkLocalDirectory(dir); err != nil {
		t.Fatalf("trusted canonical directory rejected: %v", err)
	}

	file := filepath.Join(root, "file.py")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	writable := filepath.Join(root, "writable")
	if err := os.Mkdir(writable, 0o700); err != nil {
		t.Fatal(err)
	}
	// Chmod after Mkdir so the process umask cannot mask the write bits.
	if err := os.Chmod(writable, 0o777); err != nil {
		t.Fatal(err)
	}
	groupWritable := filepath.Join(root, "group-writable")
	if err := os.Mkdir(groupWritable, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(groupWritable, 0o770); err != nil {
		t.Fatal(err)
	}

	for name, path := range map[string]string{
		"missing":         filepath.Join(root, "missing"),
		"relative":        "pkg",
		"non-canonical":   dir + "/../pkg",
		"trailing slash":  dir + "/",
		"regular file":    file,
		"symlink to dir":  link,
		"world-writable":  writable,
		"group-writable":  groupWritable,
		"empty":           "",
		"control-in-path": dir + "\n",
	} {
		if err := checkLocalDirectory(path); err != ErrPolicy {
			t.Errorf("%s (%q): got %v, want ErrPolicy", name, path, err)
		}
	}
}
