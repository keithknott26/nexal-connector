package cybersecurity

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The agent runs the honeypot loop for its whole life, enabled or not, and a
// tick that changes nothing must not rewrite the state file.
func TestHoneypotUpdateWritesOnlyWhenStateChanged(t *testing.T) {
	h := Honeypot{Directory: t.TempDir()}
	path := filepath.Join(h.Directory, "security-honeypot", "state.json")

	if err := h.update(func(*HoneypotState) {}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("an untouched default state was written: %v", err)
	}

	if err := h.update(func(s *HoneypotState) { s.Triggers = 3 }); err != nil {
		t.Fatal(err)
	}
	first, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("a changed state was not written: %v", err)
	}

	// Rebuilding identical contents, as each tick does to Ports, is not a change.
	if err := h.update(func(s *HoneypotState) { s.Ports = nil; s.Triggers = 3 }); err != nil {
		t.Fatal(err)
	}
	same, err := os.Lstat(path)
	if err != nil || !os.SameFile(first, same) {
		t.Fatalf("an unchanged state was rewritten (err %v)", err)
	}

	if err := h.update(func(s *HoneypotState) { s.Triggers = 4 }); err != nil {
		t.Fatal(err)
	}
	changed, err := os.Lstat(path)
	if err != nil || os.SameFile(first, changed) {
		t.Fatalf("a changed state was not rewritten (err %v)", err)
	}
	if st, err := h.Status(); err != nil || st.Triggers != 4 {
		t.Fatalf("state %+v, err %v", st, err)
	}
}

func TestHoneypotRunLeavesDisabledStateUnwritten(t *testing.T) {
	h := Honeypot{Directory: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.Run(ctx, nil); close(done) }()
	// Run persists once before it first waits; the lock file marks that pass.
	lock := filepath.Join(h.Directory, "security-honeypot", "lock")
	for i := 0; i < 250; i++ {
		if _, err := os.Lstat(lock); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	cancel()
	<-done
	if _, err := os.Lstat(filepath.Join(h.Directory, "security-honeypot", "state.json")); !os.IsNotExist(err) {
		t.Fatalf("a never-enabled honeypot wrote its state: %v", err)
	}
	if st, err := h.Status(); err != nil || st.Enabled || st.Status != "disabled" {
		t.Fatalf("state %+v, err %v", st, err)
	}
}
