package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewManagerRequiresHypervisor(t *testing.T) {
	dir := t.TempDir()
	_, err := NewManager(Options{DataDir: filepath.Join(dir, "sb"), Images: NewImageStore(filepath.Join(dir, "img"), nil)})
	if err == nil || !strings.Contains(err.Error(), "hypervisor required") {
		t.Fatalf("NewManager without hypervisor = %v", err)
	}
}

func TestNewManagerRejectsCorruptStateFile(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "sb")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "state.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := NewManager(Options{DataDir: data, Images: NewImageStore(filepath.Join(dir, "img"), nil), Hypervisor: &fakeHyp{}})
	if err == nil || !strings.Contains(err.Error(), "state file is invalid") {
		t.Fatalf("NewManager with corrupt state = %v", err)
	}
}

func TestNewManagerSkipsNullAndInvalidIDRecords(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "sb")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "state.json"), []byte(`[null,{"id":"../escape"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(Options{DataDir: data, Images: NewImageStore(filepath.Join(dir, "img"), nil), Hypervisor: &fakeHyp{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	m.mu.Lock()
	n := len(m.boxes)
	m.mu.Unlock()
	if n != 0 {
		t.Fatalf("loaded %d records, want 0", n)
	}
}
