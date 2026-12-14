package lanshare

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The home directory itself is refused even though it is a real, absolute,
// non-symlinked directory outside the system locations: publishing it would put
// every file the owner has on the network with one missing path component.
func TestValidateSharePathRefusesTheHomeDirectoryItself(t *testing.T) {
	dir := shareDir(t) // resolved before HOME is repointed below
	t.Setenv("HOME", dir)

	err := ValidateSharePath(dir)
	if err == nil || !strings.Contains(err.Error(), "whole home directory") {
		t.Fatalf("HOME itself: want a home-directory refusal, got %v", err)
	}

	child := filepath.Join(dir, "TimeMachine")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ValidateSharePath(child); err != nil {
		t.Errorf("a folder inside HOME must still be shareable, got %v", err)
	}
}

// A path that cannot be inspected for a reason other than not existing (here a
// component is a regular file, so lstat fails with ENOTDIR) is refused with a
// generic message rather than being mistaken for a missing folder the owner
// could simply create.
func TestValidateSharePathRefusesAnUninspectablePath(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := ValidateSharePath(filepath.Join(file, "Backups"))
	if err == nil || !strings.Contains(err.Error(), "cannot inspect") {
		t.Fatalf("path under a regular file: want a cannot-inspect refusal, got %v", err)
	}
	if strings.Contains(err.Error(), "create the folder first") {
		t.Errorf("an uninspectable path must not be reported as missing: %v", err)
	}
}

// BuildPlan validates the request before looking at the state, so an invalid
// share name yields an error and no steps even when the state would otherwise
// call for every step.
func TestBuildPlanRefusesAnInvalidRequestBeforePlanning(t *testing.T) {
	p, err := BuildPlan(Desired{Path: shareDir(t), Name: "bad;name"}, State{Filesystem: "apfs"})
	if err == nil {
		t.Fatal("want an error for an invalid share name")
	}
	if len(p.Steps) != 0 || len(p.Blocked) != 0 {
		t.Errorf("an invalid request must produce an empty plan, got %+v", p)
	}
}
