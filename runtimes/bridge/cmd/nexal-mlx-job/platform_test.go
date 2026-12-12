package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// On anything but Darwin arm64, a well-formed owner policy that loads must
// still stop at the platform gate: exit 2 with UNSUPPORTED_PLATFORM, nothing
// on stdout, and no argument echoed into the diagnostic.
func TestCLIReportsUnsupportedPlatformAfterOwnerPolicyLoads(t *testing.T) {
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		t.Skip("the platform gate only rejects non-Darwin-arm64 hosts")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)
	policy := `{"installation":{"python":"/SECRET/python","entry":"/SECRET/entry.py","config":"/SECRET/config.json"},` +
		`"entry_sha256":"` + digest + `","python_sha256":"` + digest + `","config_sha256":"` + digest + `",` +
		`"runtime_files_sha256":{"nexal_mlx/cli.py":"` + digest + `"}}`
	owner := filepath.Join(dir, "SECRET_owner.json")
	if err := os.WriteFile(owner, []byte(policy), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{
		"--owner-policy", owner,
		"--admission", filepath.Join(dir, "SECRET_admission.json"),
		"--prompt-file", filepath.Join(dir, "SECRET_prompt.txt"),
		"--attempt-id", "SECRET_ATTEMPT",
		"--model-manifest-sha256", digest,
	}
	var out, diagnostics bytes.Buffer
	code := run(context.Background(), args, &out, &diagnostics)
	if code != 2 || out.Len() != 0 || strings.Contains(diagnostics.String(), "SECRET") ||
		!strings.Contains(diagnostics.String(), "UNSUPPORTED_PLATFORM") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, out.String(), diagnostics.String())
	}
}
