package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nexal/experiments/tcp-pager/pager"
)

// runWith invokes run() with the given command line and returns its error and
// everything it wrote to stdout.
func runWith(t *testing.T, args ...string) (string, error) {
	t.Helper()
	savedArgs, savedStdout := os.Args, os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Args, os.Stdout = savedArgs, savedStdout })
	os.Args = append([]string{"nexal-pager"}, args...)
	os.Stdout = w
	out := make(chan string, 1)
	go func() { b, _ := io.ReadAll(r); out <- string(b) }()
	runErr := run()
	os.Stdout = savedStdout
	w.Close()
	return <-out, runErr
}

func TestRunRejectsInvalidInvocationsBeforeSideEffects(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"no command", nil, "commands:"},
		{"unknown command", []string{"bogus"}, "unknown command"},
		{"positional argument", []string{"selftest", "extra"}, "unexpected positional arguments"},
		{"unknown flag", []string{"selftest", "--bogus"}, "flag provided but not defined"},
		{"zero timeout", []string{"selftest", "--timeout", "0s"}, "timeout must be positive"},
		{"negative timeout", []string{"selftest", "--timeout", "-1s"}, "timeout must be positive"},
		{"timeout too long", []string{"selftest", "--timeout", "121s"}, "at most 2m"},
		{"init without dir", []string{"init"}, "init requires --dir"},
		{"donor without keys", []string{"donor"}, "donor requires --keys"},
		{"donor on public address", []string{"donor", "--keys", missing, "--listen", "8.8.8.8:4000"}, "only numeric loopback, private or link-local"},
		{"donor on host name", []string{"donor", "--keys", missing, "--listen", "localhost:4000"}, "numeric private IP:port"},
		{"donor too few pages", []string{"donor", "--keys", missing, "--pages", "1"}, "pages must be 2..256"},
		{"donor too many pages", []string{"donor", "--keys", missing, "--pages", "257"}, "pages must be 2..256"},
		{"client without keys", []string{"client", "--addr", "127.0.0.1:1"}, "client requires --keys and --addr"},
		{"client without addr", []string{"client", "--keys", missing}, "client requires --keys and --addr"},
		{"selftest too few pages", []string{"selftest", "--pages", "1"}, "pages must be 2..256"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runWith(t, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("args %q: err %v, want containing %q", tc.args, err, tc.want)
			}
			if out != "" {
				t.Fatalf("args %q: rejected invocation wrote %q to stdout", tc.args, out)
			}
			if _, statErr := os.Stat(missing); !os.IsNotExist(statErr) {
				t.Fatalf("args %q: rejected invocation created %s", tc.args, missing)
			}
		})
	}
}

func TestRunInitRefusesAnExistingDestination(t *testing.T) {
	dir := t.TempDir()
	if _, err := runWith(t, "init", "--dir", dir); err == nil {
		t.Fatal("init accepted a destination that already exists")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("refused init wrote %d entries into the existing destination", len(entries))
	}
}

func TestRunInitCreatesRoleDirectoriesAndReportsThem(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys")
	out, err := runWith(t, "init", "--dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err = json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("init output %q is not JSON: %v", out, err)
	}
	if got["created"] != dir || got["expiresInHours"] != float64(24) {
		t.Fatalf("init output = %v", got)
	}
	for _, role := range []string{"donor", "client"} {
		info, err := os.Stat(filepath.Join(dir, role))
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
			t.Fatalf("%s directory: %v, %v", role, info, err)
		}
	}
}

func TestRunSelftestEmitsAVerifiedPortableReport(t *testing.T) {
	out, err := runWith(t, "selftest", "--pages", "4", "--cache", "2", "--timeout", "30s")
	if err != nil {
		t.Fatal(err)
	}
	var r pager.Report
	if err = json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("selftest output %q is not a report: %v", out, err)
	}
	if !r.Verified || r.LogicalBytes != 4*pager.PageSize || r.CachePayloadLimitBytes != 2*pager.PageSize {
		t.Fatalf("selftest report = %+v", r)
	}
	if r.NativeHVFExecuted || r.HostRAMExpanded || r.GPUMemoryExpanded || r.MacOSGuestBooted {
		t.Fatalf("portable selftest claimed native effects: %+v", r)
	}
}

// A key directory readable by other users must stop donor before it binds or
// announces a listener, and client before it dials: the CLI has to reach
// LoadTLS's privacy check rather than any path that skips it.
func TestRunRefusesNonPrivateKeyDirectoriesBeforeNetworking(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys")
	if _, err := runWith(t, "init", "--dir", dir); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		role string
		args []string
	}{
		{"donor", []string{"donor", "--listen", "127.0.0.1:0"}},
		{"client", []string{"client", "--addr", "127.0.0.1:1"}},
	} {
		t.Run(tc.role, func(t *testing.T) {
			keys := filepath.Join(dir, tc.role)
			if err := os.Chmod(keys, 0755); err != nil {
				t.Fatal(err)
			}
			out, err := runWith(t, append(tc.args, "--keys", keys)...)
			if err == nil || !strings.Contains(err.Error(), "must be private") {
				t.Fatalf("%s with a 0755 key directory: err %v, want a privacy refusal", tc.role, err)
			}
			if out != "" {
				t.Fatalf("%s wrote %q to stdout before refusing its keys", tc.role, out)
			}
		})
	}
}
