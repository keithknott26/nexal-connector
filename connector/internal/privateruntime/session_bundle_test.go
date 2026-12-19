package privateruntime

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// multiFake serves a different payload per manifest index so multi-file
// bundles exercise the per-file download, hash and permission path.
type multiFake struct {
	*fake
	payloads [][]byte
	// afterDownload runs once each file has been written, letting a test
	// change connectivity between downloads.
	afterDownload func(index int)
}

func (f *multiFake) DownloadRuntime(_ context.Context, _, _ string, index int, w io.Writer, _ int64) error {
	f.downloads++
	_, err := w.Write(f.payloads[index])
	if f.afterDownload != nil {
		f.afterDownload(index)
	}
	return err
}

func multiFixture(t *testing.T) (*multiFake, Manager) {
	t.Helper()
	base, m := fixture(t)
	payloads := [][]byte{[]byte("entrypoint bytes"), []byte("nested helper bytes")}
	runtimeFile := file(payloads[0])
	helper := file(payloads[1])
	helper.Path = "lib/helper"
	base.session.Bundle = envelope(t, []File{runtimeFile, helper})
	f := &multiFake{fake: base, payloads: payloads}
	m.API = f
	return f, m
}

func TestMultiFileBundleWritesNestedFilesReadOnlyBeforeRun(t *testing.T) {
	f, m := multiFixture(t)
	ran := false
	m.Run = func(_ context.Context, dir, _ string) error {
		ran = true
		for i, rel := range []string{"runtime", "lib/helper"} {
			path := filepath.Join(dir, rel)
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, f.payloads[i]) {
				t.Fatalf("%s: content %q err %v", rel, got, err)
			}
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != 0500 {
				t.Fatalf("%s: mode %v err %v, want 0500", rel, info.Mode().Perm(), err)
			}
		}
		info, err := os.Stat(filepath.Join(dir, "lib"))
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
			t.Fatalf("nested directory: %v err %v, want private 0700 dir", info, err)
		}
		return nil
	}
	if err := m.once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !ran || f.downloads != 2 || f.closed != 1 {
		t.Fatalf("ran=%v downloads=%d closed=%d", ran, f.downloads, f.closed)
	}
	if entries, _ := os.ReadDir(m.Root); len(entries) != 0 {
		t.Fatal("read-only private files survived cleanup")
	}
}

func TestDisconnectBetweenDownloadsStopsBeforeNextFile(t *testing.T) {
	f, m := multiFixture(t)
	var online atomic.Bool
	online.Store(true)
	m.Connected = online.Load
	f.afterDownload = func(index int) {
		if index == 0 {
			online.Store(false)
		}
	}
	ran := false
	m.Run = func(context.Context, string, string) error { ran = true; return nil }
	if err := m.once(context.Background()); err != ErrClosed {
		t.Fatalf("err = %v, want ErrClosed", err)
	}
	if ran || f.downloads != 1 || f.closed != 1 {
		t.Fatalf("ran=%v downloads=%d closed=%d", ran, f.downloads, f.closed)
	}
	if entries, _ := os.ReadDir(m.Root); len(entries) != 0 {
		t.Fatal("partial bundle retained")
	}
}

func TestDisconnectAfterLastDownloadNeverExecutes(t *testing.T) {
	f, m := multiFixture(t)
	var online atomic.Bool
	online.Store(true)
	m.Connected = online.Load
	f.afterDownload = func(index int) {
		if index == len(f.payloads)-1 {
			online.Store(false)
		}
	}
	ran := false
	m.Run = func(context.Context, string, string) error { ran = true; return nil }
	if err := m.once(context.Background()); err != ErrClosed {
		t.Fatalf("err = %v, want ErrClosed", err)
	}
	if ran || f.downloads != 2 || f.closed != 1 {
		t.Fatalf("ran=%v downloads=%d closed=%d", ran, f.downloads, f.closed)
	}
	if entries, _ := os.ReadDir(m.Root); len(entries) != 0 {
		t.Fatal("downloaded bundle retained after disconnect")
	}
}
