package pool

import (
	"errors"
	"testing"
	"time"
)

func TestLatestAndBackupAfterCloseReturnErrClosed(t *testing.T) {
	s := testStore(t, 1<<20, nil)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Latest("project.report"); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed store served a latest manifest: %v", err)
	}
	if _, err := s.Backup(time.Now()); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed store produced a backup: %v", err)
	}
}

// A zero timestamp is refused before the lock or the catalog is touched: a
// backup with CreatedAt unset could never be restored, because RestoreCatalog
// rejects a zero CreatedAt.
func TestBackupRefusesZeroTime(t *testing.T) {
	s := testStore(t, 1<<20, nil)
	if data, err := s.Backup(time.Time{}); !errors.Is(err, ErrInvalid) || data != nil {
		t.Fatalf("zero-time backup: data=%q err=%v", data, err)
	}
}
