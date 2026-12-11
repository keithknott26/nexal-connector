package sandbox

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// TestQCOW2ToRawFileBoundaries covers the file-handling edges of ToRaw that the
// byte-level conversion tests never reach: a missing source, a header refusal
// (which must not create or truncate the destination) and an unopenable
// destination.
func TestQCOW2ToRawFileBoundaries(t *testing.T) {
	img, _ := buildQCOW(qcSpec{version: 3, bits: 9, clusters: []qcCluster{{kind: 'd', data: qcPattern(512, 1)}}})

	t.Run("missing source", func(t *testing.T) {
		dir := t.TempDir()
		dst := filepath.Join(dir, "out.raw")
		err := (QCOW2Converter{}).ToRaw(context.Background(), filepath.Join(dir, "absent.qcow2"), dst)
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("want ErrNotExist, got %v", err)
		}
		if _, err := os.Lstat(dst); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("destination created for a missing source: %v", err)
		}
	})

	t.Run("header refusal leaves existing destination untouched", func(t *testing.T) {
		dir := t.TempDir()
		src, dst := filepath.Join(dir, "bad.qcow2"), filepath.Join(dir, "out.raw")
		bad := append([]byte(nil), img...)
		bad[0] = 'X' // bad magic
		if err := os.WriteFile(src, bad, 0o600); err != nil {
			t.Fatal(err)
		}
		const keep = "previous disk contents"
		if err := os.WriteFile(dst, []byte(keep), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := (QCOW2Converter{}).ToRaw(context.Background(), src, dst); err == nil {
			t.Fatal("expected bad-magic refusal")
		}
		got, err := os.ReadFile(dst)
		if err != nil || string(got) != keep {
			t.Fatalf("destination changed by a refused conversion: %q, %v", got, err)
		}
	})

	t.Run("unopenable destination", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "ok.qcow2")
		if err := os.WriteFile(src, img, 0o600); err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(dir, "no-such-dir", "out.raw")
		if err := (QCOW2Converter{}).ToRaw(context.Background(), src, dst); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("want ErrNotExist for a destination in a missing directory, got %v", err)
		}
	})
}
