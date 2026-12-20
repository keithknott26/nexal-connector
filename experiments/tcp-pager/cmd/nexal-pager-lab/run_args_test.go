package main

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
)

// runWith invokes run() with the given command line. Every case here must be
// refused before run() creates state, binds a socket or reads stdin.
func runWith(t *testing.T, args ...string) error {
	t.Helper()
	saved := os.Args
	t.Cleanup(func() { os.Args = saved })
	os.Args = append([]string{"nexal-pager-lab"}, args...)
	// Point HOME at an empty directory so an unexpected fall-through to
	// destination() could never touch the real lab storage.
	t.Setenv("HOME", t.TempDir())
	return run()
}

func TestRunRejectsInvalidInvocationsBeforeSideEffects(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"no command", nil, "commands:"},
		{"unknown command", []string{"bogus"}, `unknown command "bogus"; commands: donor | serve`},
		{"unknown command before flag ranges", []string{"donr", "--lifetime", "31m"}, `unknown command "donr"`},
		{"unknown command before command-specific flag", []string{"bogus", "--details"}, `unknown command "bogus"`},
		{"unknown command before undefined flag", []string{"bogus", "--no-such-flag"}, `unknown command "bogus"`},
		{"positional argument", []string{"receive", "--bundle", "x", "extra"}, "unexpected arguments"},
		{"details outside addresses", []string{"networks", "--details"}, "--details is only valid with addresses"},
		{"lifetime too short", []string{"donor", "--lifetime", "500ms"}, "invalid lifetime or session limit"},
		{"lifetime too long", []string{"donor", "--lifetime", "31m"}, "invalid lifetime or session limit"},
		{"zero sessions", []string{"donor", "--sessions", "0"}, "invalid lifetime or session limit"},
		{"too many sessions", []string{"donor", "--sessions", "17"}, "invalid lifetime or session limit"},
		{"serve without state", []string{"serve"}, "serve requires the original --state directory"},
		{"receive without bundle", []string{"receive"}, "receive requires --bundle"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := runWith(t, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("args %q: err %v, want containing %q", tc.args, err, tc.want)
			}
			if errors.Is(err, errOSRAM) {
				t.Fatalf("args %q: rejected invocation reported the OS-RAM exit", tc.args)
			}
		})
	}
}

func TestRunRejectsUndefinedFlag(t *testing.T) {
	if err := runWith(t, "donor", "--no-such-flag"); err == nil {
		t.Fatal("undefined flag accepted")
	}
}

func TestRunLocalRAMTestRequiresNativeAppleSilicon(t *testing.T) {
	// --portable-only is refused on every platform, so this never reaches the
	// loopback donor even on Apple silicon.
	err := runWith(t, "local-ram-test", "--native-helper", "/nonexistent/helper", "--portable-only")
	if err == nil || !strings.Contains(err.Error(), "requires Apple-silicon macOS and the native helper") {
		t.Fatalf("err %v", err)
	}
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		if err := runWith(t, "local-ram-test", "--native-helper", "/nonexistent/helper"); err == nil {
			t.Fatal("local-ram-test accepted off Apple silicon")
		}
	}
}
