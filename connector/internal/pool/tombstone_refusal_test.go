package pool

import (
	"errors"
	"os"
	"testing"
	"time"
)

// Tombstone must refuse bad arguments, a stale expected version, an unknown key
// and a closed store without appending any manifest version.
func TestTombstoneRefusesInvalidStaleMissingAndClosed(t *testing.T) {
	now := time.Now()
	s := testStore(t, 1<<20, nil)
	blob, err := s.PutBytes(Cache, []byte("object kept by refused tombstones"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Publish(PublishRequest{Key: "kept", Blob: blob, Owner: "owner"}, nil, now, 0); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		key     string
		version uint64
		now     time.Time
	}{
		"invalid key":  {"../kept", 1, now},
		"zero version": {"kept", 0, now},
		"max version":  {"kept", ^uint64(0), now},
		"zero time":    {"kept", 1, time.Time{}},
	} {
		if _, err := s.Tombstone(tc.key, tc.version, tc.now); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: got %v, want ErrInvalid", name, err)
		}
	}
	if _, err := s.Tombstone("kept", 2, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale expected version: got %v, want ErrConflict", err)
	}
	if _, err := s.Tombstone("missing", 1, now); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unknown key: got %v, want os.ErrNotExist", err)
	}
	if _, err := s.ManifestVersion("kept", 2); err == nil {
		t.Fatal("a refused tombstone appended a manifest version")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Tombstone("kept", 1, now); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed store: got %v, want ErrClosed", err)
	}
}
