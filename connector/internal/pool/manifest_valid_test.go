package pool

import (
	"strings"
	"testing"
	"time"
)

// validManifest is the single gate every manifest passes on publish, on read
// back from disk and on backup restore. Pin each refusal so a relaxed check
// cannot slip through unnoticed, and confirm the limits are inclusive.
func TestValidManifestRefusesEachMalformedField(t *testing.T) {
	digest := strings.Repeat("a", 64)
	base := func() Manifest {
		return Manifest{
			Schema:        manifestSchema,
			Key:           "photos",
			Version:       1,
			Blob:          Blob{Digest: digest, Size: 10, Class: Protected},
			Owner:         "owner-1",
			CreatedAt:     time.Unix(1_700_000_000, 0).UTC(),
			StateAtCommit: ProtectedState,
		}
	}
	names := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = "reader"
		}
		return out
	}

	cases := []struct {
		name   string
		mutate func(*Manifest)
		want   bool
	}{
		{"baseline protected", func(*Manifest) {}, true},
		{"single-copy state", func(m *Manifest) { m.StateAtCommit = SingleCopyState }, true},
		{"cache class with cache state", func(m *Manifest) { m.Blob.Class = Cache; m.StateAtCommit = CachedState }, true},
		{"tombstone with deleted state", func(m *Manifest) { m.Tombstone = true; m.StateAtCommit = DeletedState }, true},
		{"version 2 with previous digest", func(m *Manifest) { m.Version = 2; m.PreviousSHA256 = digest }, true},
		{"zero size blob", func(m *Manifest) { m.Blob.Size = 0 }, true},
		{"64 readers at limit", func(m *Manifest) { m.AllowedReaders = names(64) }, true},
		{"64 replicas at limit", func(m *Manifest) { m.Replicas = make([]ReplicaReceipt, 64) }, true},
		{"512-byte key ref at limit", func(m *Manifest) { m.EncryptionKeyRef = strings.Repeat("k", 512) }, true},

		{"wrong schema", func(m *Manifest) { m.Schema = manifestSchema + 1 }, false},
		{"empty key", func(m *Manifest) { m.Key = "" }, false},
		{"dot-dot key", func(m *Manifest) { m.Key = ".." }, false},
		{"slash in key", func(m *Manifest) { m.Key = "a/b" }, false},
		{"version zero", func(m *Manifest) { m.Version = 0 }, false},
		{"invalid owner", func(m *Manifest) { m.Owner = "owner 1" }, false},
		{"unknown class", func(m *Manifest) { m.Blob.Class = "archive" }, false},
		{"uppercase digest", func(m *Manifest) { m.Blob.Digest = strings.Repeat("A", 64) }, false},
		{"short digest", func(m *Manifest) { m.Blob.Digest = digest[:63] }, false},
		{"negative size", func(m *Manifest) { m.Blob.Size = -1 }, false},
		{"65 readers", func(m *Manifest) { m.AllowedReaders = names(65) }, false},
		{"invalid reader name", func(m *Manifest) { m.AllowedReaders = []string{"ok", "bad/name"} }, false},
		{"65 replicas", func(m *Manifest) { m.Replicas = make([]ReplicaReceipt, 65) }, false},
		{"513-byte key ref", func(m *Manifest) { m.EncryptionKeyRef = strings.Repeat("k", 513) }, false},
		{"zero created time", func(m *Manifest) { m.CreatedAt = time.Time{} }, false},
		{"version 1 with previous digest", func(m *Manifest) { m.PreviousSHA256 = digest }, false},
		{"version 2 without previous digest", func(m *Manifest) { m.Version = 2 }, false},
		{"version 2 with malformed previous digest", func(m *Manifest) { m.Version = 2; m.PreviousSHA256 = "xyz" }, false},
		{"tombstone not deleted", func(m *Manifest) { m.Tombstone = true }, false},
		{"cache class claims protected", func(m *Manifest) { m.Blob.Class = Cache }, false},
		{"protected class claims cache state", func(m *Manifest) { m.StateAtCommit = CachedState }, false},
		{"protected class claims degraded", func(m *Manifest) { m.StateAtCommit = DegradedState }, false},
		{"protected class claims deleted without tombstone", func(m *Manifest) { m.StateAtCommit = DeletedState }, false},
		{"empty state", func(m *Manifest) { m.StateAtCommit = "" }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := base()
			tc.mutate(&m)
			if got := validManifest(m); got != tc.want {
				t.Fatalf("validManifest = %v, want %v", got, tc.want)
			}
		})
	}
}
