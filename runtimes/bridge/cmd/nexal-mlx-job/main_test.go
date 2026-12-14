package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	bridge "nexal/runtimebridge"
)

func TestCLIRejectsWithoutLeakingArguments(t *testing.T) {
	for _, args := range [][]string{
		nil, {"--unknown-SECRET_PROMPT"}, {"--max-tokens", "SECRET_PROMPT"},
		{"--timeout", "SECRET_PROMPT"}, {"SECRET_PROMPT"},
		{"--owner-policy", "/private/SECRET_PROMPT"},
	} {
		var out, diagnostics bytes.Buffer
		code := run(context.Background(), args, &out, &diagnostics)
		if code != 2 || out.Len() != 0 || strings.Contains(diagnostics.String(), "SECRET") ||
			!strings.Contains(diagnostics.String(), "INPUT_REJECTED") {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, out.String(), diagnostics.String())
		}
	}
}

func TestCLIHelp(t *testing.T) {
	var out, diagnostics bytes.Buffer
	if run(context.Background(), []string{"--help"}, &out, &diagnostics) != 0 ||
		!strings.Contains(out.String(), "Darwin arm64 only") || diagnostics.Len() != 0 {
		t.Fatal("help failed")
	}
}

func TestCLIErrorCodes(t *testing.T) {
	for _, tc := range []struct {
		err    error
		code   string
		status int
	}{
		{context.Canceled, "CANCELED", 130},
		{context.DeadlineExceeded, "DEADLINE_EXCEEDED", 124},
		{bridge.ErrPlatform, "UNSUPPORTED_PLATFORM", 2},
		{bridge.ErrPolicy, "OWNER_POLICY_REJECTED", 2},
		{bridge.ErrAdmission, "ADMISSION_REJECTED", 2},
		{bridge.ErrResult, "RESULT_REJECTED", 1},
		{bridge.ErrOutputLimit, "OUTPUT_LIMIT_EXCEEDED", 1},
		{bridge.ErrBusy, "LOCAL_RUNTIME_BUSY", 1},
		{errors.New("SECRET_PROMPT /private/secret"), "LOCAL_INFERENCE_FAILED", 1},
	} {
		var diagnostics bytes.Buffer
		status := emitError(&diagnostics, tc.err)
		if status != tc.status || !strings.Contains(diagnostics.String(), tc.code) ||
			strings.Contains(diagnostics.String(), "SECRET") {
			t.Fatalf("status=%d output=%q", status, diagnostics.String())
		}
	}
}

// With every required flag present, an owner policy that cannot be loaded must
// stop the job before admission or the runtime is touched, with a stable code
// and without echoing the policy path or any other argument.
func TestCLIRejectsUnloadableOwnerPolicyWithoutLeakingPath(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "SECRET_owner.json")
	garbage := filepath.Join(dir, "SECRET_garbage.json")
	if err := os.WriteFile(garbage, []byte("SECRET_PROMPT not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{missing, garbage, "relative/SECRET_owner.json"} {
		args := []string{
			"--owner-policy", owner,
			"--admission", filepath.Join(dir, "SECRET_admission.json"),
			"--prompt-file", filepath.Join(dir, "SECRET_prompt.txt"),
			"--attempt-id", "SECRET_ATTEMPT",
			"--model-manifest-sha256", strings.Repeat("a", 64),
		}
		var out, diagnostics bytes.Buffer
		code := run(context.Background(), args, &out, &diagnostics)
		if code != 2 || out.Len() != 0 || strings.Contains(diagnostics.String(), "SECRET") ||
			!strings.Contains(diagnostics.String(), "OWNER_POLICY_REJECTED") {
			t.Fatalf("owner=%q code=%d stdout=%q stderr=%q", owner, code, out.String(), diagnostics.String())
		}
	}
}

func TestCLIErrorCodeForInputRejection(t *testing.T) {
	var diagnostics bytes.Buffer
	if status := emitError(&diagnostics, bridge.ErrInput); status != 2 ||
		!strings.Contains(diagnostics.String(), "INPUT_REJECTED") {
		t.Fatalf("status=%d output=%q", status, diagnostics.String())
	}
}

// Each required flag is checked before the owner policy is opened: dropping any
// one of them (or passing it empty) must yield INPUT_REJECTED, not the
// OWNER_POLICY_REJECTED a missing policy file would otherwise produce, and must
// not echo any of the remaining arguments.
func TestCLIRejectsEachMissingRequiredFlagBeforeLoadingPolicy(t *testing.T) {
	dir := t.TempDir()
	required := [][2]string{
		{"--owner-policy", filepath.Join(dir, "SECRET_owner.json")},
		{"--admission", filepath.Join(dir, "SECRET_admission.json")},
		{"--prompt-file", filepath.Join(dir, "SECRET_prompt.txt")},
		{"--attempt-id", "SECRET_ATTEMPT"},
		{"--model-manifest-sha256", strings.Repeat("a", 64)},
	}
	for skip := range required {
		for _, empty := range []bool{false, true} {
			var args []string
			for i, f := range required {
				switch {
				case i != skip:
					args = append(args, f[0], f[1])
				case empty:
					args = append(args, f[0], "")
				}
			}
			var out, diagnostics bytes.Buffer
			code := run(context.Background(), args, &out, &diagnostics)
			if code != 2 || out.Len() != 0 || strings.Contains(diagnostics.String(), "SECRET") ||
				!strings.Contains(diagnostics.String(), "INPUT_REJECTED") {
				t.Fatalf("without %s (empty=%v): code=%d stdout=%q stderr=%q",
					required[skip][0], empty, code, out.String(), diagnostics.String())
			}
		}
	}
}
