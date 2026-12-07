package lanshare

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ExecRunner runs commands for real.
//
// It is the only place in this package that touches the process table, and it is
// deliberately small: argv goes straight to exec.CommandContext with no shell,
// and the environment is emptied so nothing inherited can change how a command
// about to run as root behaves.
type ExecRunner struct{}

// Run executes name with args and returns combined output.
func (ExecRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	// An empty environment, not the inherited one. PATH is irrelevant because
	// every program is an absolute path, but variables like DYLD_INSERT_LIBRARIES
	// are not irrelevant, and inheriting them into a privileged command is how a
	// library gets loaded into a root process.
	cmd.Env = []string{}
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		// The command's own output is the useful part; the exit status alone says
		// nothing actionable. It is printed to the owner's terminal, so nothing a
		// terminal treats as a control function may survive: C0 (ESC), DEL, and the
		// C1 range, where U+009B is a one-rune CSI honoured like ESC [. A failing
		// diskutil or sharing invocation echoes back the path it was given, so this
		// text is not always the system tool's own wording. Whitespace controls
		// (newline, tab) are kept so multi-line output stays readable.
		text = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) && !unicode.IsSpace(r) {
				return -1
			}
			return r
		}, text)
		text = strings.TrimSpace(text)
		// Bounded so a runaway program cannot flood a terminal.
		if len(text) > 2048 {
			// Back up to a rune boundary so a multi-byte character is never split.
			cut := 2048
			for cut > 0 && !utf8.RuneStart(text[cut]) {
				cut--
			}
			text = text[:cut] + "… (truncated)"
		}
		if text == "" {
			return "", err
		}
		return text, fmt.Errorf("%w: %s", err, text)
	}
	return text, nil
}

// Available reports whether the system tools this package needs are present.
//
// Called before anything else so a non-macOS machine gets one clear answer
// instead of a confusing failure from the first command tried.
func Available() error {
	for _, p := range []string{SharingPath, DiskutilPath, LaunchctlPath} {
		if _, err := exec.LookPath(p); err != nil {
			return fmt.Errorf("lanshare: %s is not present; LAN Time Machine sharing requires macOS", p)
		}
	}
	return nil
}
