package diaglog

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestToggleRaisesLevelAndWritesDiagnosticsFile(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	logs := filepath.Join(dir, "logs")
	var stderr bytes.Buffer
	c := New(&stderr, 0 /* slog.LevelInfo */, cfg, logs)
	logger := c.Logger()

	logger.Debug("hidden before")
	c.Sync(logger)
	if c.On() || strings.Contains(stderr.String(), "hidden before") {
		t.Fatalf("debug record leaked while diagnostic mode is off: %q", stderr.String())
	}

	if err := SetEnabled(cfg, true); err != nil {
		t.Fatal(err)
	}
	if !Enabled(cfg) {
		t.Fatal("flag file not visible")
	}
	c.Sync(logger)
	if !c.On() {
		t.Fatal("diagnostic mode not applied from the flag file")
	}
	logger.With("component", "mesh").Debug("visible during", "peer", "m4")
	if !strings.Contains(stderr.String(), "visible during") {
		t.Fatalf("debug record missing from the ordinary log: %q", stderr.String())
	}
	diag, err := os.ReadFile(filepath.Join(logs, FileName))
	if err != nil || !strings.Contains(string(diag), "visible during") || !strings.Contains(string(diag), `"component":"mesh"`) {
		t.Fatalf("diagnostics file missing record: %q (%v)", diag, err)
	}

	if err := SetEnabled(cfg, false); err != nil {
		t.Fatal(err)
	}
	if err := SetEnabled(cfg, false); err != nil {
		t.Fatalf("turning off twice must be harmless: %v", err)
	}
	c.Sync(logger)
	if c.On() {
		t.Fatal("diagnostic mode still on after the flag was removed")
	}
	stderr.Reset()
	logger.Debug("hidden after")
	if strings.Contains(stderr.String(), "hidden after") {
		t.Fatal("debug record logged after diagnostic mode was turned off")
	}
}

func TestWatchStopsWithContext(t *testing.T) {
	dir := t.TempDir()
	c := New(&bytes.Buffer{}, 0, filepath.Join(dir, "config.json"), "")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Watch(ctx, 10e6, c.Logger()); close(done) }()
	cancel()
	<-done
}

func TestRotatingFileKeepsOneRotation(t *testing.T) {
	p := filepath.Join(t.TempDir(), "d.log")
	r := NewRotatingFile(p, 64)
	line := []byte(strings.Repeat("x", 40) + "\n")
	for i := 0; i < 5; i++ {
		if _, err := r.Write(line); err != nil {
			t.Fatal(err)
		}
	}
	_ = r.Close()
	if st, err := os.Stat(p); err != nil || st.Size() > 64 {
		t.Fatalf("current file not capped: %v %v", st, err)
	}
	if _, err := os.Stat(p + ".1"); err != nil {
		t.Fatalf("rotation missing: %v", err)
	}
}

func TestRedactRemovesTokenLikeStrings(t *testing.T) {
	secrets := []string{
		"eyJhbGciOiJIUzI1NiJ9abcdefGHIJKL0123456789",
		"enr_9f8e7d6c5b4a",
		"s3cr3t-pass",
		"0E4F2A6B-1C3D-4E5F-8A9B-0C1D2E3F4A5B",
		"hunter2",
		"aa:bb:cc:dd:ee:01",
		"MC4CAQAwBQYDK2VwBCIEIA",
	}
	in := strings.Join([]string{
		`Authorization: Bearer eyJhbGciOiJIUzI1NiJ9abcdefGHIJKL0123456789`,
		`code enr_9f8e7d6c5b4a`,
		`{"setupKey":"0E4F2A6B-1C3D-4E5F-8A9B-0C1D2E3F4A5B","password":"s3cr3t-pass","credentialRejected":false}`,
		`smb://keith:hunter2@m4.nexal`,
		`mac aa:bb:cc:dd:ee:01`,
		"-----BEGIN PRIVATE KEY-----\nMC4CAQAwBQYDK2VwBCIEIA\n-----END PRIVATE KEY-----",
	}, "\n")
	out := Redact(in)
	for _, s := range secrets {
		if strings.Contains(out, s) {
			t.Errorf("secret %q survived redaction:\n%s", s, out)
		}
	}
	for _, keep := range []string{`"credentialRejected":false`, "m4.nexal"} {
		if !strings.Contains(out, keep) {
			t.Errorf("harmless text %q was removed:\n%s", keep, out)
		}
	}
}

func TestTailStartsAtLineBoundary(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.log")
	if err := os.WriteFile(p, []byte("first line\nsecond line\nthird\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := Tail(p, 16); got != "third\n" {
		t.Fatalf("Tail = %q", got)
	}
	if Tail(filepath.Join(t.TempDir(), "missing"), 10) != "" {
		t.Fatal("missing file must yield empty tail")
	}
}

// A cut that lands exactly between two lines already starts on a line
// boundary, so the first line inside the window is whole and must be kept.
func TestTailKeepsWholeFirstLineWhenCutLandsOnBoundary(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.log")
	if err := os.WriteFile(p, []byte("first\nsecond\nthird\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := Tail(p, 13); got != "second\nthird\n" {
		t.Fatalf("cut on a boundary: Tail = %q", got)
	}
	if got := Tail(p, 14); got != "second\nthird\n" {
		t.Fatalf("cut on the newline itself: Tail = %q", got)
	}
	if got := Tail(p, 12); got != "third\n" {
		t.Fatalf("cut inside a line: Tail = %q", got)
	}
	if got := Tail(p, 0); got != "" {
		t.Fatalf("zero budget: Tail = %q", got)
	}
}

// A file that fits the budget comes back whole, and a single line longer than
// the window yields its last bytes without opening on a split character.
func TestTailWholeFileAndOverlongLine(t *testing.T) {
	dir := t.TempDir()
	small := filepath.Join(dir, "small.log")
	if err := os.WriteFile(small, []byte("only\nlines\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := Tail(small, 64); got != "only\nlines\n" {
		t.Fatalf("whole file: Tail = %q", got)
	}
	long := filepath.Join(dir, "long.log")
	if err := os.WriteFile(long, []byte("abcdefghij"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := Tail(long, 4); got != "ghij" {
		t.Fatalf("overlong line: Tail = %q", got)
	}
	// "é" is two bytes, so a 5-byte window over "aéééé" opens mid-character.
	multi := filepath.Join(dir, "multi.log")
	if err := os.WriteFile(multi, []byte("a\u00e9\u00e9\u00e9\u00e9"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := Tail(multi, 5)
	if !utf8.ValidString(got) || got != "\u00e9\u00e9" {
		t.Fatalf("split rune: Tail = %q", got)
	}
}

func TestSetEnabledIsIdempotentAndCreatesDirectory(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "nested", "config.json")
	if Enabled(cfg) {
		t.Fatal("flag must start off")
	}
	for range 2 {
		if err := SetEnabled(cfg, true); err != nil {
			t.Fatal(err)
		}
		if !Enabled(cfg) {
			t.Fatal("flag not set")
		}
	}
	st, err := os.Stat(FlagPath(cfg))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("flag file perm = %v, err = %v", st, err)
	}
	for range 2 {
		if err := SetEnabled(cfg, false); err != nil {
			t.Fatal(err)
		}
		if Enabled(cfg) {
			t.Fatal("flag not cleared")
		}
	}
}

func TestTailReturnsWholeSmallFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.log")
	if err := os.WriteFile(p, []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := Tail(p, 1024); got != "one\ntwo\n" {
		t.Fatalf("Tail = %q", got)
	}
}

func TestRedactLeavesOrdinaryLogTextAlone(t *testing.T) {
	in := `{"level":"INFO","msg":"peer connected","tokenCount":3,"host":"m4.nexal:7443"}`
	if out := Redact(in); out != in {
		t.Fatalf("ordinary text changed:\n%s", out)
	}
}

func TestRedactKeyValueFormAndLongRuns(t *testing.T) {
	out := Redact("api_key=abc123secret&mode=fast token=42 note=" + strings.Repeat("a", 40) + " blob=" + strings.Repeat("aB3", 14))
	for _, gone := range []string{"abc123secret", strings.Repeat("aB3", 14)} {
		if strings.Contains(out, gone) {
			t.Errorf("%q survived redaction: %s", gone, out)
		}
	}
	for _, keep := range []string{"mode=fast", "token=42", strings.Repeat("a", 40)} {
		if !strings.Contains(out, keep) {
			t.Errorf("harmless text %q was removed: %s", keep, out)
		}
	}
}

func TestTailWithoutNewlineKeepsTruncatedBytes(t *testing.T) {
	p := filepath.Join(t.TempDir(), "log")
	if err := os.WriteFile(p, []byte("abcdefghij"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := Tail(p, 4); got != "ghij" {
		t.Fatalf("Tail = %q", got)
	}
}

func TestLevelAndGroupedLoggerReachBothSinks(t *testing.T) {
	dir := t.TempDir()
	var stderr bytes.Buffer
	c := New(&stderr, slog.LevelWarn, filepath.Join(dir, "config.json"), filepath.Join(dir, "logs"))
	if got := c.Level(); got != slog.LevelWarn {
		t.Fatalf("baseline level = %v, want WARN", got)
	}
	c.Set(true)
	if got := c.Level(); got != slog.LevelDebug {
		t.Fatalf("diagnostic level = %v, want DEBUG", got)
	}

	c.Logger().WithGroup("mesh").With("peer", "m4").Debug("grouped", "state", "up")
	for name, out := range map[string]string{"ordinary log": stderr.String(), "diagnostics file": readDiag(t, dir)} {
		if !strings.Contains(out, `"mesh":{"peer":"m4","state":"up"}`) {
			t.Errorf("%s lost the group or attrs: %q", name, out)
		}
	}
}

func readDiag(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "logs", FileName))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLogDirIsUnderHomeAndPlatformSpecific(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	got, err := LogDir()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, ".local", "state", "nexal", "logs")
	if runtime.GOOS == "darwin" {
		want = filepath.Join(home, "Library", "Logs", "Nexal")
	}
	if got != want {
		t.Fatalf("LogDir() = %q, want %q", got, want)
	}
}

func TestLogDirReportsMissingHome(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "plan9" {
		t.Skip("home lookup does not use $HOME on this platform")
	}
	t.Setenv("HOME", "")
	if got, err := LogDir(); err == nil {
		t.Fatalf("LogDir() = %q, want an error when the home directory is unknown", got)
	}
}

func TestRotatingFileCloseReopensAppendsAndReportsOpenErrors(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sub", "d.log")
	r := NewRotatingFile(p, 1024)
	if err := r.Close(); err != nil {
		t.Fatalf("close before any write: %v", err)
	}
	if _, err := r.Write([]byte("one\n")); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	// A write after Close reopens in append mode and keeps the earlier bytes.
	if _, err := r.Write([]byte("two\n")); err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	if b, err := os.ReadFile(p); err != nil || string(b) != "one\ntwo\n" {
		t.Fatalf("contents %q err %v", b, err)
	}

	// A parent path that is a regular file cannot be created as a directory.
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	bad := NewRotatingFile(filepath.Join(blocker, "d.log"), 1024)
	if n, err := bad.Write([]byte("x")); err == nil || n != 0 {
		t.Fatalf("expected open error, got n=%d err=%v", n, err)
	}
}

func TestSetEnabledReportsFilesystemErrorsWithoutLeakingPaths(t *testing.T) {
	root := t.TempDir()

	// The configuration directory cannot be created because a file is in the way.
	blocker := filepath.Join(root, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := SetEnabled(filepath.Join(blocker, "config.json"), true)
	if err == nil || err.Error() != "cannot create the configuration directory" {
		t.Fatalf("enable under a file: err = %v", err)
	}

	// The flag path is a non-empty directory, so it can be neither written nor removed.
	cfg := filepath.Join(root, "config.json")
	if err := os.MkdirAll(filepath.Join(FlagPath(cfg), "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := SetEnabled(cfg, true); err == nil || err.Error() != "cannot write the diagnostics flag" {
		t.Fatalf("enable over a directory: err = %v", err)
	}
	if err := SetEnabled(cfg, false); err == nil || err.Error() != "cannot remove the diagnostics flag" {
		t.Fatalf("disable over a directory: err = %v", err)
	}
}

func TestRotatingFileOversizeWriteAndExistingSize(t *testing.T) {
	p := filepath.Join(t.TempDir(), "d.log")
	big := []byte(strings.Repeat("y", 100) + "\n")

	// A single write larger than the cap lands in an empty file without
	// rotating: there is nothing to rotate away.
	r := NewRotatingFile(p, 64)
	if _, err := r.Write(big); err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	if _, err := os.Stat(p + ".1"); !os.IsNotExist(err) {
		t.Fatalf("empty file must not rotate, stat err=%v", err)
	}

	// A fresh writer counts the existing file size, so the next write rotates
	// the oversize content to .1 and starts a new file.
	r2 := NewRotatingFile(p, 64)
	small := []byte("small\n")
	if _, err := r2.Write(small); err != nil {
		t.Fatal(err)
	}
	_ = r2.Close()
	old, err := os.ReadFile(p + ".1")
	if err != nil || !bytes.Equal(old, big) {
		t.Fatalf("rotation should hold the old content: %q %v", old, err)
	}
	cur, err := os.ReadFile(p)
	if err != nil || !bytes.Equal(cur, small) {
		t.Fatalf("current file should hold only the new write: %q %v", cur, err)
	}
}

func TestControllerWithoutLogDirStillLogsAndDerivedLoggersDoNotPanic(t *testing.T) {
	dir := t.TempDir()
	var stderr bytes.Buffer
	c := New(&stderr, slog.LevelInfo, filepath.Join(dir, "config.json"), "")
	c.Set(true) // diagnostic mode with no diagnostics file must not touch a nil file sink
	logger := c.Logger().WithGroup("mesh").With("peer", "m4")
	logger.Debug("no file sink", "state", "up")
	if !strings.Contains(stderr.String(), `"mesh":{"peer":"m4","state":"up"}`) {
		t.Fatalf("ordinary log lost the record: %q", stderr.String())
	}
	if !c.Set(false) { // turning off closes the file only when one exists
		t.Fatal("Set(false) reported no change")
	}
	stderr.Reset()
	logger.Debug("hidden again")
	if stderr.Len() != 0 {
		t.Fatalf("debug record leaked after diagnostic mode off: %q", stderr.String())
	}
}

func TestRotatingFileWriteReportsOpenErrorWhenPathIsADirectory(t *testing.T) {
	p := filepath.Join(t.TempDir(), "d.log")
	if err := os.Mkdir(p, 0o700); err != nil {
		t.Fatal(err)
	}
	r := NewRotatingFile(p, 1024)
	if n, err := r.Write([]byte("x")); err == nil || n != 0 {
		t.Fatalf("expected open error for a directory path, got n=%d err=%v", n, err)
	}
	// The failed open must leave the file unset so Close stays a no-op.
	if err := r.Close(); err != nil {
		t.Fatalf("close after failed open: %v", err)
	}
}

func TestSetReportsNoChangeWhenStateIsAlreadyApplied(t *testing.T) {
	dir := t.TempDir()
	c := New(&bytes.Buffer{}, slog.LevelWarn, filepath.Join(dir, "config.json"), filepath.Join(dir, "logs"))
	if c.Set(false) {
		t.Fatal("Set(false) on a fresh controller reported a change")
	}
	if c.Level() != slog.LevelWarn {
		t.Fatalf("level = %v, want baseline warn", c.Level())
	}
	if !c.Set(true) {
		t.Fatal("Set(true) reported no change")
	}
	if c.Set(true) {
		t.Fatal("repeated Set(true) reported a change")
	}
	if !c.On() || c.Level() != slog.LevelDebug {
		t.Fatalf("on=%v level=%v, want on at debug", c.On(), c.Level())
	}
	if !c.Set(false) || c.Level() != slog.LevelWarn {
		t.Fatalf("Set(false) did not restore the baseline level: %v", c.Level())
	}
}

func TestTailWithNonPositiveMaxIsEmpty(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.log")
	if err := os.WriteFile(p, []byte("line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, max := range []int64{0, -1} {
		if got := Tail(p, max); got != "" {
			t.Fatalf("Tail(max=%d) = %q, want empty", max, got)
		}
	}
}
