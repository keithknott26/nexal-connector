package cybersecurity

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A second writer (another connector process, or a check racing the tick)
// must get "canary state busy" at once rather than blocking on the lock.
func TestCanaryLockedRefusesWhileLockIsHeld(t *testing.T) {
	dir := t.TempDir()
	if _, err := (Canary{Directory: dir}).Status(); err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(filepath.Join(dir, "security-canary", "lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := (Canary{Directory: dir}).Status(); done <- err }()
	select {
	case err := <-done:
		if err == nil || err.Error() != "canary state busy" {
			t.Fatalf("err = %v, want canary state busy", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Status blocked on a held canary lock")
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if _, err := (Canary{Directory: dir}).Status(); err != nil {
		t.Fatalf("Status after the lock was released: %v", err)
	}
}

// A FIFO planted as state.json must be refused, not read: the non-blocking
// open keeps it from hanging waiting for a writer.
func TestCanaryLockedRefusesNonRegularStateWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	d := filepath.Join(dir, "security-canary")
	if err := os.Mkdir(d, 0700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(d, "state.json"), 0600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	done := make(chan error, 1)
	go func() { _, err := (Canary{Directory: dir}).Status(); done <- err }()
	select {
	case err := <-done:
		if err == nil || err.Error() != "unsafe canary state" {
			t.Fatalf("err = %v, want unsafe canary state", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Status blocked opening a FIFO state file")
	}
}
