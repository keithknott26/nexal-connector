package pool

import (
	"testing"
	"time"
)

// ProtectionStatus must never report more durability than the manifest and its
// fresh receipts support: a consented single copy stays "single-copy" (not
// "degraded", which implies a second copy once existed), and losing that copy
// is "unavailable". Cache and tombstoned manifests answer from the manifest
// alone, without consulting receipts.
func TestProtectionStatusSingleCopyCacheAndTombstone(t *testing.T) {
	now := time.Now()
	registry := NewRegistry(func() time.Time { return now })
	identity := enrolledIdentity(t, registry)
	s := testStore(t, 1<<20, nil)

	blob, err := s.PutBytes(Protected, []byte("only one device holds this"))
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := s.Receipt(identity, Protected, blob.Digest, now)
	if err != nil {
		t.Fatal(err)
	}
	single, err := s.Publish(PublishRequest{Key: "single", Blob: blob, Owner: "owner",
		AllowSingleCopy: true, Replicas: []ReplicaReceipt{receipt}}, registry, now, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if got := ProtectionStatus(single.Manifest, registry, now, time.Hour, nil); got != SingleCopyState {
		t.Fatalf("consented single copy reported as %q", got)
	}
	lost := map[string]bool{receipt.DeviceID: true}
	if got := ProtectionStatus(single.Manifest, registry, now, time.Hour, lost); got != UnavailableState {
		t.Fatalf("lost single copy reported as %q", got)
	}
	if got := ProtectionStatus(single.Manifest, registry, now.Add(time.Hour), time.Hour, nil); got != UnavailableState {
		t.Fatalf("expired single-copy receipt reported as %q", got)
	}

	cached, err := s.PutBytes(Cache, []byte("evictable object"))
	if err != nil {
		t.Fatal(err)
	}
	entry, err := s.Publish(PublishRequest{Key: "cached", Blob: cached, Owner: "owner"}, nil, now, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := ProtectionStatus(entry.Manifest, nil, now, time.Hour, nil); got != CachedState {
		t.Fatalf("cache manifest reported as %q", got)
	}

	tomb, err := s.Tombstone("single", single.Manifest.Version, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := ProtectionStatus(tomb.Manifest, registry, now, time.Hour, nil); got != DeletedState {
		t.Fatalf("tombstone reported as %q", got)
	}
}
