package config

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func TestShareWhileActiveDefaultsOnAndOffSticks(t *testing.T) {
	// t.TempDir is created 0755 under the default umask, and Save refuses a
	// config directory anyone else can read, so the file goes in a 0700 child.
	dir := filepath.Join(t.TempDir(), "nexal")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.json")
	c := Config{Version: 1, Coordinator: "https://coordinator.example", Name: "Mac", Listen: "127.0.0.1:8765",
		Paused: true, MemoryLimitBytes: 512 << 20, ReserveMemoryBytes: 1 << 30, IdleSeconds: 300}
	if err := Save(path, c); err != nil {
		t.Fatalf("fixture config must save: %v", err)
	}
	// A file written before the field existed (no "shareWhileActive" line) loads as on.
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The leading comma is taken with the field so the result stays valid JSON
	// whether or not the field is the last one in the object.
	stripped := regexp.MustCompile(`,\s*"shareWhileActive": (true|false)`).ReplaceAll(b, nil)
	if string(stripped) == string(b) {
		t.Fatalf("fixture still names shareWhileActive; the default path would not be exercised:\n%s", b)
	}
	b = stripped
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got.ShareWhileActive {
		t.Fatal("a configuration without the field must default to on")
	}
	// Turned off, it stays off across save and load.
	got.ShareWhileActive = false
	if err := Save(path, got); err != nil {
		t.Fatal(err)
	}
	again, err := Load(path)
	if err != nil || again.ShareWhileActive {
		t.Fatalf("off must stick: %v %v", again.ShareWhileActive, err)
	}
}
