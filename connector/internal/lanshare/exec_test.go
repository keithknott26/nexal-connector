package lanshare

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"unicode/utf8"
)

func shPath(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("/bin/sh"); err != nil {
		t.Skip("/bin/sh not available")
	}
	return "/bin/sh"
}

func TestExecRunnerReturnsTrimmedOutputWithoutShellOrEnvironment(t *testing.T) {
	sh := shPath(t)
	t.Setenv("NEXAL_LANSHARE_LEAK", "inherited")
	out, err := ExecRunner{}.Run(context.Background(), sh, "-c", `printf '  [%s]\n' "${NEXAL_LANSHARE_LEAK-unset}"`)
	if err != nil {
		t.Fatal(err)
	}
	if out != "[unset]" {
		t.Fatalf("output = %q, want trimmed output with an empty environment", out)
	}
}

func TestExecRunnerFailureCarriesBoundedOutput(t *testing.T) {
	sh := shPath(t)
	_, err := ExecRunner{}.Run(context.Background(), sh, "-c", "echo boom; exit 3")
	var ee *exec.ExitError
	if err == nil || !errors.As(err, &ee) || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v, want wrapped exit error carrying command output", err)
	}

	out, err := ExecRunner{}.Run(context.Background(), sh, "-c", "head -c 5000 /dev/zero | tr '\\0' x; exit 1")
	if err == nil {
		t.Fatal("expected failure")
	}
	if !strings.HasSuffix(out, "… (truncated)") || len(out) > 2048+len("… (truncated)") {
		t.Fatalf("output not truncated: len=%d", len(out))
	}

	out, err = ExecRunner{}.Run(context.Background(), sh, "-c", "exit 2")
	if out != "" || err == nil || !errors.As(err, &ee) {
		t.Fatalf("silent failure: out=%q err=%v", out, err)
	}
}

func TestExecRunnerHonoursContextAndMissingProgram(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (ExecRunner{}).Run(ctx, shPath(t), "-c", "echo hi"); err == nil {
		t.Fatal("cancelled context ran the command")
	}
	if _, err := (ExecRunner{}).Run(context.Background(), "/nonexistent/nexal-tool"); err == nil {
		t.Fatal("missing program accepted")
	}
}

func TestExecRunnerTruncationKeepsValidUTF8(t *testing.T) {
	sh := shPath(t)
	// One leading byte puts a 2-byte rune across the 2048-byte cut.
	out, err := ExecRunner{}.Run(context.Background(), sh, "-c", "printf x; i=0; while [ $i -lt 2000 ]; do printf 'é'; i=$((i+1)); done; exit 1")
	if err == nil {
		t.Fatal("expected failure")
	}
	if !strings.HasSuffix(out, "… (truncated)") || !utf8.ValidString(out) {
		t.Fatalf("truncated output is not valid UTF-8 (len=%d)", len(out))
	}
}

func TestAvailableMatchesPresenceOfSystemTools(t *testing.T) {
	missing := ""
	for _, p := range []string{SharingPath, DiskutilPath, LaunchctlPath} {
		if _, err := exec.LookPath(p); err != nil {
			missing = p
			break
		}
	}
	err := Available()
	if missing == "" {
		if err != nil {
			t.Fatalf("Available() = %v, want nil when every tool is present", err)
		}
		return
	}
	if err == nil {
		t.Fatalf("Available() = nil, want an error because %s is missing", missing)
	}
	if !strings.Contains(err.Error(), "requires macOS") {
		t.Fatalf("Available() error %q does not explain the macOS requirement", err)
	}
}

func TestExecRunnerFailureStripsTerminalControlCharacters(t *testing.T) {
	sh := shPath(t)
	// A failing command echoes back what it was given, so the text reaching the
	// owner's terminal can carry an escape sequence that repaints the line, a
	// one-rune CSI (U+009B), or a DEL that erases the character before it.
	out, err := ExecRunner{}.Run(context.Background(), sh, "-c", `printf 'de\033[2Kni\177ed\302\233Jhere\n'; exit 1`)
	if err == nil {
		t.Fatal("expected failure")
	}
	for _, bad := range []string{"\x1b", "\x7f", "\u009b"} {
		if strings.Contains(out, bad) {
			t.Fatalf("output %q still carries control character %q", out, bad)
		}
		if strings.Contains(err.Error(), bad) {
			t.Fatalf("error %q still carries control character %q", err, bad)
		}
	}
	if out != "de[2KniedJhere" {
		t.Fatalf("output = %q, want the visible text with control functions removed", out)
	}
	// Newline and tab are whitespace, not control functions: multi-line output
	// stays readable instead of being run together.
	out, err = ExecRunner{}.Run(context.Background(), sh, "-c", "printf 'first\\n\\tsecond\\n'; exit 1")
	if err == nil {
		t.Fatal("expected failure")
	}
	if out != "first\n\tsecond" {
		t.Fatalf("output = %q, want newline and tab preserved", out)
	}
}

func TestExecRunnerBoundHoldsAfterControlCharactersAreStripped(t *testing.T) {
	sh := shPath(t)
	// 3000 escapes strip to nothing, so the remaining text must be reported in
	// full rather than measured against the bound before the strip.
	out, err := ExecRunner{}.Run(context.Background(), sh, "-c", `i=0; while [ $i -lt 3000 ]; do printf '\033'; i=$((i+1)); done; printf tail; exit 1`)
	if err == nil {
		t.Fatal("expected failure")
	}
	if out != "tail" {
		t.Fatalf("output = %q, want %q", out, "tail")
	}
	// Past the bound on visible characters alone, truncation still applies.
	out, err = ExecRunner{}.Run(context.Background(), sh, "-c", `head -c 5000 /dev/zero | tr '\0' x; printf '\033[2K'; exit 1`)
	if err == nil {
		t.Fatal("expected failure")
	}
	if !strings.HasSuffix(out, "… (truncated)") || len(out) > 2048+len("… (truncated)") {
		t.Fatalf("output not truncated after stripping: len=%d", len(out))
	}
}
