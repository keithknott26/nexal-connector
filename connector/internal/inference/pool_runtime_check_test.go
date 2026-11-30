package inference

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writePoolMarker(t *testing.T, dir, mlx, mlxlm, tf string) {
	t.Helper()
	b, err := json.Marshal(map[string]string{"MLX": mlx, "MLXLM": mlxlm, "Transformers": tf})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(poolMarker(dir), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCheckPoolRuntimeStates(t *testing.T) {
	dir := t.TempDir()
	if rt := CheckPoolRuntime(dir); rt.Ready || rt.Reason == "" {
		t.Fatalf("missing marker must be not ready with a reason: %+v", rt)
	}

	if err := os.WriteFile(poolMarker(dir), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rt := CheckPoolRuntime(dir); rt.Ready || rt.Reason == "" {
		t.Fatalf("corrupt marker must be not ready: %+v", rt)
	}

	writePoolMarker(t, dir, "0.0.0", PoolMLXLMVersion, PoolTransformersVersion)
	if rt := CheckPoolRuntime(dir); rt.Ready || rt.Reason == "" {
		t.Fatalf("version mismatch must be not ready: %+v", rt)
	}

	writePoolMarker(t, dir, PoolMLXVersion, PoolMLXLMVersion, PoolTransformersVersion)
	if rt := CheckPoolRuntime(dir); rt.Ready {
		t.Fatalf("missing interpreter must be not ready: %+v", rt)
	}

	// A directory where the interpreter should be is not an interpreter.
	if err := os.MkdirAll(PoolPython(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if rt := CheckPoolRuntime(dir); rt.Ready {
		t.Fatalf("directory interpreter must be not ready: %+v", rt)
	}
	if err := os.RemoveAll(PoolPython(dir)); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(PoolPython(dir), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	rt := CheckPoolRuntime(dir)
	if !rt.Ready || rt.Python != filepath.Join(dir, "venv-pool", "bin", "python3") {
		t.Fatalf("complete runtime must be ready: %+v", rt)
	}
}
