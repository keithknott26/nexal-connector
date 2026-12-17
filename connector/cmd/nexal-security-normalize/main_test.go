package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nexal/connector/internal/cybersecurity"
)

func buildBin(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "normalize")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

func run(t *testing.T, bin, stdin string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return stdout.String(), stderr.String(), code
}

func TestCLI(t *testing.T) {
	bin := buildBin(t)
	ts := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	alert := `{"event_type":"alert","timestamp":"` + ts + `","alert":{"signature_id":2001,"severity":1}}`
	flags := []string{"-source-id", "capture_1", "-rules-version", "public_1"}

	t.Run("missing flags", func(t *testing.T) {
		if _, _, code := run(t, bin, ""); code != 2 {
			t.Fatalf("exit %d, want 2", code)
		}
	})
	t.Run("missing rules-version", func(t *testing.T) {
		if _, _, code := run(t, bin, "", "-source-id", "capture_1"); code != 2 {
			t.Fatalf("exit %d, want 2", code)
		}
	})
	t.Run("positional arguments rejected", func(t *testing.T) {
		if _, _, code := run(t, bin, "", append(flags, "extra.json")...); code != 2 {
			t.Fatalf("exit %d, want 2", code)
		}
	})
	t.Run("alerts emitted and non-alerts skipped", func(t *testing.T) {
		out, _, code := run(t, bin, `{"event_type":"dns"}`+"\n"+alert+"\n", flags...)
		if code != 0 {
			t.Fatalf("exit %d", code)
		}
		if n := strings.Count(out, "\n"); n != 1 || !strings.Contains(out, "suricata_2001") {
			t.Fatalf("unexpected output %q", out)
		}
	})
	t.Run("invalid line reports line number", func(t *testing.T) {
		_, errOut, code := run(t, bin, alert+"\nnot json\n", flags...)
		if code != 1 || !strings.Contains(errOut, "line 2") {
			t.Fatalf("exit %d stderr %q", code, errOut)
		}
	})
	t.Run("oversized line is rejected", func(t *testing.T) {
		big := strings.Repeat("x", cybersecurity.MaxEVEBytes+2)
		_, errOut, code := run(t, bin, big+"\n", flags...)
		if code != 1 || !strings.Contains(errOut, "line limit exceeded") {
			t.Fatalf("exit %d stderr %q", code, errOut)
		}
	})
	t.Run("maximal event with a CRLF line ending is accepted", func(t *testing.T) {
		// Same size limit as a bare-LF line: the "\r" belongs to the line ending, not the event.
		full := alert + strings.Repeat(" ", cybersecurity.MaxEVEBytes-len(alert))
		for _, ending := range []string{"\n", "\r\n"} {
			out, errOut, code := run(t, bin, full+ending, flags...)
			if code != 0 || !strings.Contains(out, "suricata_2001") {
				t.Fatalf("ending %q: exit %d stdout %q stderr %q", ending, code, out, errOut)
			}
		}
	})
	t.Run("empty input succeeds with no output", func(t *testing.T) {
		out, errOut, code := run(t, bin, "", flags...)
		if code != 0 || out != "" || errOut != "" {
			t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
		}
	})
	t.Run("final line without newline is processed", func(t *testing.T) {
		out, _, code := run(t, bin, alert, flags...)
		if code != 0 || !strings.Contains(out, "suricata_2001") {
			t.Fatalf("exit %d stdout %q", code, out)
		}
	})
	t.Run("invalid source-id is rejected without echoing it", func(t *testing.T) {
		out, errOut, code := run(t, bin, alert+"\n", "-source-id", "../secret/path", "-rules-version", "public_1")
		if code != 2 || out != "" || strings.Contains(errOut, "secret") {
			t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
		}
	})
	t.Run("invalid rules-version is rejected without echoing it", func(t *testing.T) {
		out, errOut, code := run(t, bin, alert+"\n", "-source-id", "capture_1", "-rules-version", "bad version!")
		if code != 2 || out != "" || strings.Contains(errOut, "bad version") {
			t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
		}
	})
	// The ruleset version only labels alerts, so a capture without one used to
	// exit 0 under a version no event could carry -- and an empty capture did the
	// same for a bad source-id. A bad invocation must fail whatever the input.
	t.Run("invalid flags are rejected even when no alert is read", func(t *testing.T) {
		for _, stdin := range []string{"", `{"event_type":"dns"}` + "\n"} {
			for _, args := range [][]string{
				{"-source-id", "../secret/path", "-rules-version", "public_1"},
				{"-source-id", "capture_1", "-rules-version", "bad version!"},
				{"-source-id", "capture_1", "-rules-version", strings.Repeat("v", 41)},
				{"-source-id", strings.Repeat("c", 81), "-rules-version", "public_1"},
			} {
				out, errOut, code := run(t, bin, stdin, args...)
				if code != 2 || out != "" || strings.Contains(errOut, "secret") || strings.Contains(errOut, "bad version") {
					t.Fatalf("args %q stdin %q: exit %d stdout %q stderr %q", args, stdin, code, out, errOut)
				}
			}
		}
	})
	t.Run("longest valid flags are accepted", func(t *testing.T) {
		out, _, code := run(t, bin, alert+"\n", "-source-id", strings.Repeat("c", 80), "-rules-version", strings.Repeat("v", 40))
		if code != 0 || !strings.Contains(out, "suricata_2001") {
			t.Fatalf("exit %d stdout %q", code, out)
		}
	})
	// Event IDs are the coordinator's retry key, derived from source-id and line
	// number. The line counter must include skipped non-alert lines, so the same
	// capture replayed yields the same IDs and identical alerts on different
	// lines stay distinct.
	t.Run("event IDs follow line numbers and are stable on replay", func(t *testing.T) {
		stdin := `{"event_type":"dns"}` + "\n" + alert + "\n" + alert + "\n"
		ids := func() []string {
			out, errOut, code := run(t, bin, stdin, flags...)
			if code != 0 {
				t.Fatalf("exit %d stderr %q", code, errOut)
			}
			var got []string
			dec := json.NewDecoder(strings.NewReader(out))
			for dec.More() {
				var e cybersecurity.Event
				if err := dec.Decode(&e); err != nil {
					t.Fatalf("decode %q: %v", out, err)
				}
				got = append(got, e.EventID)
			}
			return got
		}
		first, second := ids(), ids()
		if len(first) != 2 || first[0] == first[1] {
			t.Fatalf("want two distinct IDs, got %q", first)
		}
		if first[0] != second[0] || first[1] != second[1] {
			t.Fatalf("replay changed IDs: %q then %q", first, second)
		}
		for i, line := range []uint64{2, 3} {
			want, err := cybersecurity.NormalizeEVE([]byte(alert), "capture_1", line, "public_1", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if first[i] != want.EventID {
				t.Fatalf("alert on line %d has ID %q, want %q", line, first[i], want.EventID)
			}
		}
	})
	// /dev/full fails every write with ENOSPC, so an alert that cannot be
	// written must end the run with exit 1 rather than being dropped silently.
	t.Run("unwritable output fails the run", func(t *testing.T) {
		full, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
		if err != nil {
			t.Skipf("no /dev/full: %v", err)
		}
		defer full.Close()
		cmd := exec.Command(bin, flags...)
		cmd.Stdin = strings.NewReader(alert + "\n")
		cmd.Stdout = full
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err = cmd.Run()
		ee, ok := err.(*exec.ExitError)
		if !ok || ee.ExitCode() != 1 || !strings.Contains(stderr.String(), "output unavailable") {
			t.Fatalf("err %v stderr %q", err, stderr.String())
		}
	})
	t.Run("events before a bad line are still emitted", func(t *testing.T) {
		out, errOut, code := run(t, bin, alert+"\nnot json\n", flags...)
		if code != 1 || strings.Count(out, "\n") != 1 || !strings.Contains(errOut, "line 2") {
			t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
		}
	})
}
