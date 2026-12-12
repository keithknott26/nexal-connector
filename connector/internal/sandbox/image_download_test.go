package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A body cut short of its declared Content-Length must surface as an
// interruption and leave neither the partial file nor the destination behind.
func TestDownloadInterruptedBodyLeavesNoPartFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		w.Write([]byte("short"))
		// Returning early with fewer bytes than declared makes the server
		// close the connection, so the client sees an unexpected EOF.
	}))
	defer srv.Close()
	want, err := ParseImageDigest("sha256:" + strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	st := NewImageStore(t.TempDir(), nil)
	dest := filepath.Join(st.Dir, "img")
	err = st.download(context.Background(), srv.URL, dest, want)
	if err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("truncated body err = %v, want interruption", err)
	}
	for _, p := range []string{dest, dest + ".part"} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s left behind after interrupted download", p)
		}
	}
}

// When the mirror streams without a Content-Length, progress stays pinned at
// the start of the download band instead of dividing by an unknown total, and a
// matching digest still publishes the file.
func TestDownloadUnknownLengthReportsFloorProgressAndPublishes(t *testing.T) {
	body := []byte(strings.Repeat("nexal-image-", 64))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(body[:10])
		w.(http.Flusher).Flush() // forces chunked encoding: no Content-Length
		w.Write(body[10:])
	}))
	defer srv.Close()
	sum := sha256.Sum256(body)
	want, err := ParseImageDigest("sha256:" + hex.EncodeToString(sum[:]))
	if err != nil {
		t.Fatal(err)
	}
	var reports []int
	ctx := WithProgress(context.Background(), func(step string, percent int) {
		if step != StepDownload {
			t.Errorf("unexpected progress step %q", step)
		}
		reports = append(reports, percent)
	})
	st := NewImageStore(t.TempDir(), nil)
	dest := filepath.Join(st.Dir, "img")
	if err := st.download(ctx, srv.URL, dest, want); err != nil {
		t.Fatalf("download: %v", err)
	}
	if len(reports) == 0 {
		t.Fatal("no progress reported")
	}
	for _, p := range reports {
		if p != 5 {
			t.Fatalf("progress with unknown length = %v, want all 5", reports)
		}
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != string(body) {
		t.Fatalf("published file = %q, %v", got, err)
	}
	if _, err := os.Stat(dest + ".part"); err == nil {
		t.Error(".part left behind after successful download")
	}
}
