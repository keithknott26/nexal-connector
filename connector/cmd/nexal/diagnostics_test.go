package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nexal/connector/internal/diaglog"
	"nexal/connector/internal/mesh"
	"nexal/connector/internal/sysinfo"
	"nexal/connector/internal/wol"
)

func TestDiagnosticsToggle(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.json")
	ctx := context.Background()
	if err := diagnosticsCommand(ctx, []string{"--on", "--config", cfg}); err != nil {
		t.Fatal(err)
	}
	if !diaglog.Enabled(cfg) {
		t.Fatal("--on did not create the flag")
	}
	if err := diagnosticsCommand(ctx, []string{"--status", "--config", cfg}); err != nil || !diaglog.Enabled(cfg) {
		t.Fatalf("--status changed or failed: %v", err)
	}
	if err := diagnosticsCommand(ctx, []string{"--off", "--config", cfg}); err != nil {
		t.Fatal(err)
	}
	if diaglog.Enabled(cfg) {
		t.Fatal("--off did not remove the flag")
	}
	if err := diagnosticsCommand(ctx, []string{"--on", "--off", "--config", cfg}); err == nil {
		t.Fatal("--on with --off must be refused")
	}
	if err := diagnosticsCommand(ctx, []string{"--bundle", "relative.txt", "--config", cfg}); err == nil {
		t.Fatal("a relative bundle path must be refused")
	}
}

func TestDiagnosticsBundleRedactsSecrets(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	logs := filepath.Join(dir, "logs")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	secrets := map[string]string{
		"bearer":   "eyJhbGciOiJFUzI1NiJ9Zm9vYmFyYmF6cXV4MTIzNDU2Nzg5",
		"setupKey": "A1B2C3D4-E5F6-4711-9ABC-DEF012345678",
		"password": "correct-horse-9",
		"enroll":   "enr_7h3s3cr3tc0d3",
		"mac":      "a4:83:e7:12:34:56",
		"prefix":   "192.168.77.0/24",
		"lanKey":   strings.Repeat("9f", 32),
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(logs, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(diaglog.AgentLogName, `{"level":"INFO","msg":"agent started"}`+"\n"+
		`{"level":"DEBUG","msg":"oops","Authorization":"Bearer `+secrets["bearer"]+`"}`+"\n")
	write(diaglog.FileName, `{"level":"DEBUG","msg":"rejoin","setupKey":"`+secrets["setupKey"]+`","enroll":"`+secrets["enroll"]+`"}`+"\n")
	write(diaglog.AppLogName, `2026-10-02T10:00:00Z ui service link opened vnc://keith:`+secrets["password"]+`@m4.nexal`+"\n")

	src := bundleSources{
		Now: func() time.Time { return time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC) },
		Status: func(context.Context) ([]byte, error) {
			return []byte(`{"version":"1.2.3","mesh":{"providerAvailable":true,"lifecycle":"connected","pq":"protected",` +
				`"peers":[{"id":"x","name":"m2","lifecycle":"connected","path":"direct","pq":"protected","tunnelAddress":"100.92.1.2"}]},` +
				`"presence":{"connected":true,"online":["h1","h2"],"hosts":[]},` +
				`"wake":{"macs":["` + secrets["mac"] + `"],"wakeForNetwork":"enabled","reported":true}}`), nil
		},
		Runtime: func(context.Context) (mesh.RuntimeDetail, error) {
			return mesh.RuntimeDetail{DaemonVersion: "0.59.0", CLIVersion: "0.59.0", ManagementConnected: true,
				QuantumResistance: true, SelfAddress: "100.92.1.1", Networks: []string{},
				Peers: []mesh.RuntimePeerDetail{{FQDN: "m2.nexal.local", TunnelAddress: "100.92.1.2", ConnStatus: "connected",
					ConnectionType: "p2p", ICELocal: "host", ICERemote: "host", PQ: mesh.PQProtected}}}, nil
		},
		Wake: func(context.Context) wol.Facts {
			return wol.Facts{MACs: []string{secrets["mac"]}, Prefixes: []string{secrets["prefix"]}, LANKey: secrets["lanKey"],
				WakeForNetwork: wol.WakeEnabled}
		},
		Host: func(context.Context) sysinfo.Info {
			return sysinfo.Info{OS: "macOS 27.0", Model: "Mac mini", Chip: "Apple M4"}
		},
		LogDir: logs,
	}
	out := buildDiagnosticsBundle(context.Background(), cfg, src)
	for name, s := range secrets {
		if strings.Contains(out, s) {
			t.Errorf("%s %q leaked into the bundle:\n%s", name, s, out)
		}
	}
	for _, want := range []string{
		"runtimeVersion: daemon=0.59.0", "macs=1", "lanKeyPrefixes=1", "lanKeyPresent=true",
		"lastReportAccepted=true", "presence: connected=true online=2", "pq=protected",
		"tunnelAddress: 100.92.1.1", "agent started", "m4.nexal",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("bundle is missing %q:\n%s", want, out)
		}
	}
}

func TestLiveBundleSourcesWiresEverySourceAndLogDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	src := liveBundleSources(filepath.Join(home, "config.json"))
	if src.Now == nil || src.Status == nil || src.Runtime == nil || src.Wake == nil || src.Host == nil {
		t.Fatalf("live bundle sources left a source unset: %+v", src)
	}
	want, err := diaglog.LogDir()
	if err != nil || src.LogDir != want || !strings.HasPrefix(src.LogDir, home) {
		t.Fatalf("LogDir = %q, want %q under %q (err %v)", src.LogDir, want, home, err)
	}
	if d := time.Since(src.Now()); d < 0 || d > time.Minute {
		t.Fatalf("Now is not the wall clock: %v", d)
	}
}

// --bundle with an absolute path writes an owner-only file even when no agent is
// running (every live source degrades to a note instead of failing the command).
func TestDiagnosticsBundleWritesOwnerOnlyFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg := filepath.Join(home, "config.json")
	out := filepath.Join(t.TempDir(), "bundle.txt")
	if err := diagnosticsCommand(context.Background(), []string{"--bundle", out, "--config", cfg}); err != nil {
		t.Fatalf("bundle command failed: %v", err)
	}
	info, err := os.Stat(out)
	if err != nil {
		t.Fatalf("bundle file not written: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("bundle file is empty")
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("bundle permissions = %o, want 600", perm)
	}
	// An unwritable destination is reported without echoing the path.
	bad := filepath.Join(t.TempDir(), "missing-dir", "bundle.txt")
	err = diagnosticsCommand(context.Background(), []string{"--bundle", bad, "--config", cfg})
	if err == nil || strings.Contains(err.Error(), bad) {
		t.Fatalf("unwritable bundle error = %v", err)
	}
}

// Saving a bundle over an existing file must not inherit that file's wider
// permissions: the bundle carries log tails, and CLI-CONTRACT.md promises 0600.
func TestDiagnosticsBundleTightensExistingFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg := filepath.Join(home, "config.json")
	out := filepath.Join(t.TempDir(), "bundle.txt")
	stale := strings.Repeat("stale bundle from an earlier save\n", 4096)
	if err := os.WriteFile(out, []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}
	// Chmod, not the WriteFile mode, so the test does not depend on the umask.
	if err := os.Chmod(out, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := diagnosticsCommand(context.Background(), []string{"--bundle", out, "--config", cfg}); err != nil {
		t.Fatalf("bundle command failed: %v", err)
	}
	info, err := os.Stat(out)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("bundle permissions over an existing file = %o, want 600", perm)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "neXal connector diagnostics bundle") || strings.Contains(string(data), "stale bundle") {
		t.Fatalf("existing file was not replaced by the bundle: %.80q", data)
	}
}

// writeOwnerOnly must report a destination it cannot open rather than claim the
// bundle was saved, and must not create anything when the parent is missing.
func TestWriteOwnerOnlyRefusesUnopenableDestination(t *testing.T) {
	dir := t.TempDir()
	if err := writeOwnerOnly(dir, []byte("bundle")); err == nil {
		t.Fatal("writing over a directory succeeded")
	}
	missing := filepath.Join(dir, "missing", "bundle.txt")
	if err := writeOwnerOnly(missing, []byte("bundle")); err == nil {
		t.Fatal("writing under a missing directory succeeded")
	}
	if _, err := os.Stat(filepath.Dir(missing)); !os.IsNotExist(err) {
		t.Fatalf("missing parent was created: %v", err)
	}
}

// The bundle "never fails": each unavailable source must be named as such, and
// a status body that is not JSON must not be reported as agent state.
func TestDiagnosticsBundleReportsUnavailableSources(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.json")
	src := bundleSources{
		Now:    func() time.Time { return time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC) },
		Status: func(context.Context) ([]byte, error) { return []byte("<html>not json</html>"), nil },
		Runtime: func(context.Context) (mesh.RuntimeDetail, error) {
			return mesh.RuntimeDetail{}, errors.New("daemon not running")
		},
	}
	out := buildDiagnosticsBundle(context.Background(), cfg, src)
	for _, want := range []string{
		"unavailable: daemon not running",
		"unavailable: status is not readable JSON",
		"(log directory unknown)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("bundle is missing %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "(log directory unknown)"); n != 3 {
		t.Errorf("want one log-directory notice per log, got %d:\n%s", n, out)
	}
	// Without readable status there is no agent state to print, and nil Host
	// and Wake sources are skipped rather than called.
	for _, absent := range []string{"coordinatorHealthy:", "agent: macs=", "local: macs=", "os: ", "runtimeVersion:"} {
		if strings.Contains(out, absent) {
			t.Errorf("bundle unexpectedly contains %q:\n%s", absent, out)
		}
	}
}

// A log whose last line has no newline must not run into the next section's
// header, which would hide that section from anyone scanning the bundle.
func TestDiagnosticsBundleTerminatesUnfinishedLogTail(t *testing.T) {
	dir := t.TempDir()
	logs := filepath.Join(dir, "logs")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logs, diaglog.AgentLogName), []byte("last agent line without newline"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := bundleSources{
		Now:    func() time.Time { return time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC) },
		LogDir: logs,
	}
	out := buildDiagnosticsBundle(context.Background(), filepath.Join(dir, "config.json"), src)
	if !strings.Contains(out, "last agent line without newline\n\n== "+diaglog.FileName) {
		t.Fatalf("unfinished tail was not terminated before the next section:\n%s", out)
	}
	if !strings.Contains(out, "(empty or missing)") {
		t.Fatalf("missing logs are not reported:\n%s", out)
	}
}
