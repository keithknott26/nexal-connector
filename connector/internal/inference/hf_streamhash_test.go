package inference

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestStreamHash(t *testing.T) {
	ctx := context.Background()
	t.Run("hashes the body and reports progress", func(t *testing.T) {
		f := newFakeHF(t)
		data := f.files["config.json"]
		var last int64
		sum, body, err := f.client().StreamHash(ctx, testRepo, testRev, "config.json", int64(len(data)), false, func(n int64) { last = n })
		if err != nil {
			t.Fatal(err)
		}
		if sum != shaHex(data) {
			t.Errorf("sum = %s", sum)
		}
		if body != nil {
			t.Errorf("body returned without keep: %d bytes", len(body))
		}
		if last != int64(len(data)) {
			t.Errorf("progress ended at %d", last)
		}
	})
	t.Run("keep returns the bytes", func(t *testing.T) {
		f := newFakeHF(t)
		data := f.files["config.json"]
		_, body, err := f.client().StreamHash(ctx, testRepo, testRev, "config.json", int64(len(data)), true, nil)
		if err != nil || string(body) != string(data) {
			t.Fatalf("body mismatch (%v)", err)
		}
	})
	t.Run("keep refuses files too large to inspect", func(t *testing.T) {
		f := newFakeHF(t)
		_, _, err := f.client().StreamHash(ctx, testRepo, testRev, "config.json", MaxJSONFileBytes+1, true, nil)
		wantCode(t, err, "size_overflow")
	})
	t.Run("short body is a size mismatch", func(t *testing.T) {
		f := newFakeHF(t)
		data := f.files["config.json"]
		_, _, err := f.client().StreamHash(ctx, testRepo, testRev, "config.json", int64(len(data))+1, false, nil)
		wantCode(t, err, "size_mismatch")
	})
	t.Run("streamed overflow", func(t *testing.T) {
		f := newFakeHF(t)
		data := f.files["config.json"]
		f.fileHook = func(w http.ResponseWriter, r *http.Request, name string, d []byte) bool {
			w.WriteHeader(200)
			w.Write(d)
			w.(http.Flusher).Flush()
			w.Write([]byte(strings.Repeat("X", 64)))
			return true
		}
		_, _, err := f.client().StreamHash(ctx, testRepo, testRev, "config.json", int64(len(data)), false, nil)
		wantCode(t, err, "size_overflow")
	})
	t.Run("missing file", func(t *testing.T) {
		f := newFakeHF(t)
		_, _, err := f.client().StreamHash(ctx, testRepo, testRev, "nope.bin", 10, false, nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})
}
