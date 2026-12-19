package pool

import (
	"errors"
	"path/filepath"
	"testing"
)

// A NewStore that fails has registered no storage charge, so it must not release
// one. It used to clean up through Close, which drops the directory's Admission
// entry unconditionally: opening a directory this process already owns failed
// with ErrConflict as intended, but also erased the live owner's charge, so the
// host under-reported (and over-admitted against) bytes it was still holding.
func TestFailedNewStoreKeepsTheOwnersStorageCharge(t *testing.T) {
	a, err := NewAdmission(AdmissionOptions{Capacity: Resources{1000, 1000, 1000}})
	if err != nil {
		t.Fatal(err)
	}
	// macOS puts TempDir under /var, a symlink the store refuses to follow.
	temp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	options := StoreOptions{Directory: filepath.Join(temp, "pool"), QuotaBytes: 1000,
		MaxObjectBytes: 1 << 20, Admission: a, FreeBytes: func() (uint64, error) { return 1 << 30, nil }}
	owner, err := NewStore(options)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	blob, err := owner.PutBytes(Cache, []byte("0123456789"))
	if err != nil {
		t.Fatal(err)
	}
	if _, used, _, _ := a.Snapshot(); used.StorageBytes != 10 {
		t.Fatalf("owner charged %d bytes, want 10", used.StorageBytes)
	}

	if _, err := NewStore(options); !errors.Is(err, ErrConflict) {
		t.Fatalf("second open of an owned directory = %v, want ErrConflict", err)
	}
	if _, used, _, _ := a.Snapshot(); used.StorageBytes != 10 {
		t.Fatalf("failed open left %d bytes charged, want the owner's 10", used.StorageBytes)
	}

	// The owner is unaffected and still releases its own charge on Close.
	if err := owner.Check(Cache, blob.Digest); err != nil {
		t.Fatalf("owner lost its object: %v", err)
	}
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
	if _, used, _, _ := a.Snapshot(); used.StorageBytes != 0 {
		t.Fatalf("closed owner left %d bytes charged", used.StorageBytes)
	}
}
