package privateruntime

import "testing"

// A signed manifest must list the "runtime" entrypoint and stay within the
// 32 GiB bundle ceiling, even when every individual file is within its own limit.
func TestVerifyRequiresRuntimeEntryAndBoundsTotalSize(t *testing.T) {
	sized := func(path string, size int64) File {
		f := file([]byte("x"))
		f.Path, f.Size = path, size
		return f
	}
	const maxFile = int64(16 << 30)

	if _, err := Verify(envelope(t, []File{sized("lib/helper", 1)})); err != ErrClosed {
		t.Fatalf("manifest without runtime: got %v, want ErrClosed", err)
	}
	// Exactly at the ceiling is accepted.
	if _, err := Verify(envelope(t, []File{sized("runtime", maxFile), sized("weights", maxFile)})); err != nil {
		t.Fatalf("bundle of exactly 32 GiB: got %v, want nil", err)
	}
	// One byte over is refused although each file is individually allowed.
	if _, err := Verify(envelope(t, []File{sized("runtime", maxFile), sized("weights", maxFile), sized("extra", 1)})); err != ErrClosed {
		t.Fatalf("bundle over 32 GiB: got %v, want ErrClosed", err)
	}
	// A single file over 16 GiB is refused on its own.
	if _, err := Verify(envelope(t, []File{sized("runtime", maxFile+1)})); err != ErrClosed {
		t.Fatalf("file over 16 GiB: got %v, want ErrClosed", err)
	}
}
