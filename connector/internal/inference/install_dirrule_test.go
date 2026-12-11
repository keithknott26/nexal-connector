package inference

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestCheckModelDirExact pins the runtime's directory rule applied right
// before a staged model is renamed into place: exactly the declared files
// plus the manifest, every one a regular file that is not group/other
// writable. Each rejection must carry the "unexpected_file" code so the user
// is told to reinstall rather than seeing a raw filesystem error.
func TestCheckModelDirExact(t *testing.T) {
	files := []PinFile{{Name: "model.safetensors"}, {Name: "config.json"}}
	write := func(t *testing.T, dir, name string, mode os.FileMode) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), mode); err != nil {
			t.Fatal(err)
		}
		// Chmod explicitly: WriteFile's mode is filtered by the umask.
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	good := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		for _, n := range []string{"model.safetensors", "config.json", ManifestFileName} {
			write(t, dir, n, 0o644)
		}
		return dir
	}
	wantUnexpected := func(t *testing.T, err error) {
		t.Helper()
		var e *Error
		if !errors.As(err, &e) || e.Code != "unexpected_file" {
			t.Fatalf("err = %v, want unexpected_file", err)
		}
	}

	t.Run("exact set passes", func(t *testing.T) {
		if err := checkModelDirExact(good(t), files); err != nil {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("missing manifest", func(t *testing.T) {
		dir := good(t)
		if err := os.Remove(filepath.Join(dir, ManifestFileName)); err != nil {
			t.Fatal(err)
		}
		wantUnexpected(t, checkModelDirExact(dir, files))
	})
	t.Run("extra file", func(t *testing.T) {
		dir := good(t)
		write(t, dir, "stray.bin", 0o644)
		wantUnexpected(t, checkModelDirExact(dir, files))
	})
	t.Run("same count but undeclared name", func(t *testing.T) {
		dir := good(t)
		if err := os.Rename(filepath.Join(dir, "config.json"), filepath.Join(dir, "other.json")); err != nil {
			t.Fatal(err)
		}
		wantUnexpected(t, checkModelDirExact(dir, files))
	})
	t.Run("group writable", func(t *testing.T) {
		dir := good(t)
		write(t, dir, "config.json", 0o664)
		wantUnexpected(t, checkModelDirExact(dir, files))
	})
	t.Run("other writable", func(t *testing.T) {
		dir := good(t)
		write(t, dir, "config.json", 0o646)
		wantUnexpected(t, checkModelDirExact(dir, files))
	})
	t.Run("symlink instead of file", func(t *testing.T) {
		dir := good(t)
		target := filepath.Join(t.TempDir(), "real")
		write(t, filepath.Dir(target), "real", 0o644)
		p := filepath.Join(dir, "model.safetensors")
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
		wantUnexpected(t, checkModelDirExact(dir, files))
	})
	t.Run("subdirectory instead of file", func(t *testing.T) {
		dir := good(t)
		p := filepath.Join(dir, "config.json")
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(p, 0o755); err != nil {
			t.Fatal(err)
		}
		wantUnexpected(t, checkModelDirExact(dir, files))
	})
	t.Run("missing directory surfaces the read error", func(t *testing.T) {
		err := checkModelDirExact(filepath.Join(t.TempDir(), "absent"), files)
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("err = %v, want not-exist", err)
		}
	})
}
