package smbshare

import (
	"bytes"
	"testing"
)

// A relative configuration path could resolve against whatever directory the
// helper is launched from, so smbpasswd must only ever be pointed at an
// absolute private path -- even when the username itself is valid.
func TestBuildPasswordArgsRejectsRelativeConfigPath(t *testing.T) {
	for _, p := range []string{"smb.conf", "./private/smb.conf", "../smb.conf", ""} {
		if args, err := BuildPasswordArgs(p, "owner@example.test"); err == nil {
			t.Errorf("BuildPasswordArgs(%q) = %v, want error", p, args)
		}
	}
}

// limitWriter bounds the diagnostic output read from samba tools. A write that
// would cross the limit is refused whole: nothing of it is retained, and the
// bytes accepted before it are left intact.
func TestLimitWriterRefusesWriteCrossingLimit(t *testing.T) {
	w := &limitWriter{limit: 8}
	if n, err := w.Write([]byte("12345")); err != nil || n != 5 {
		t.Fatalf("first write = %d, %v; want 5, nil", n, err)
	}
	if n, err := w.Write([]byte("6789")); err == nil || n != 0 {
		t.Fatalf("overflowing write = %d, %v; want 0 and an error", n, err)
	}
	if !bytes.Equal(w.data, []byte("12345")) {
		t.Fatalf("data after refused write = %q, want %q", w.data, "12345")
	}
	// Filling exactly to the limit is allowed.
	if n, err := w.Write([]byte("678")); err != nil || n != 3 {
		t.Fatalf("write to exact limit = %d, %v; want 3, nil", n, err)
	}
	if string(w.data) != "12345678" {
		t.Fatalf("data = %q, want %q", w.data, "12345678")
	}
	if _, err := w.Write([]byte("9")); err == nil {
		t.Fatal("write past a full buffer succeeded")
	}
}
