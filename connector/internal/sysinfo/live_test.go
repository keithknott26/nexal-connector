package sysinfo

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestLiveParsers(t *testing.T) {
	cpu := parseCPU([]byte("CPU usage: 20.0% user, 10.0% sys, 70.0% idle\nCPU usage: 1.0% user, 2.0% sys, 97.0% idle"))
	if cpu == nil || *cpu != 3 {
		t.Fatal("must use the latest measured CPU interval", cpu)
	}
	if parseCPU([]byte("CPU usage: 1% user, 2% sys, 101% idle")) != nil {
		t.Fatal("invalid CPU accepted")
	}
	if parseCPU([]byte("unavailable")) != nil {
		t.Fatal("unknown CPU should not be zero")
	}
	m := parseAvailable([]byte("Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free: 10.\nPages speculative: 2.\n"), 1<<30)
	if m == nil || *m != 12*16384 {
		t.Fatal("invalid free memory", m)
	}
	if parseAvailable([]byte("page size of 16384 bytes\nPages free: 999999999999.\nPages speculative: 2.\n"), 1<<30) != nil {
		t.Fatal("overflow accepted")
	}
	if got := parseBackup([]byte("/Volumes/private-owner/Backups.backupdb/Secret Mac/2025-01-02-030405")); got == "" || strings.Contains(got, "Secret") {
		t.Fatal("timestamp not sanitized", got)
	}
	if parseBackup([]byte("Permission denied")) != "" {
		t.Fatal("error mistaken for backup")
	}
}
func TestMaterialUsesMetricValues(t *testing.T) {
	x, y := 12.5, 12.5
	a, b := Info{CPUUsagePercent: &x, ReportedAt: "one"}, Info{CPUUsagePercent: &y, ReportedAt: "two"}
	if Material(a, b) {
		t.Fatal("pointer allocation and timestamp are not a material metric change")
	}
	y = 30
	if !Material(a, b) {
		t.Fatal("CPU change was dropped")
	}
}

func TestLoadAverageParsingAndMaterialChanges(t *testing.T) {
	a, b, c := parseLoadAverage([]byte("{ 0.00 1.25 2.50 }\n"))
	if a == nil || *a != 0 || b == nil || *b != 1.25 || c == nil || *c != 2.5 {
		t.Fatal("load averages not parsed")
	}
	for _, bad := range []string{"{ NaN 1 2 }", "{ +Inf 1 2 }", "{ -1 2 3 }", "{ 1000001 2 3 }", "{ 1 2 }", "vm.loadavg: { 1 2 3 }"} {
		if x, _, _ := parseLoadAverage([]byte(bad)); x != nil {
			t.Fatalf("accepted malformed load %q", bad)
		}
	}
	before := Info{LoadAverage1m: a, LoadAverage5m: b, LoadAverage15m: c}
	clone, _, _ := parseLoadAverage([]byte("{ 0 1.25 2.50 }"))
	after := before
	after.LoadAverage1m = clone
	if Material(before, after) {
		t.Fatal("equal pointer-backed values caused update")
	}
	changed := 0.5
	after.LoadAverage1m = &changed
	if !Material(before, after) {
		t.Fatal("real load change was not reported")
	}
	raw, err := json.Marshal(before)
	if err != nil || !strings.Contains(string(raw), `"loadAverage1m":0`) {
		t.Fatal("measured zero load omitted", string(raw), err)
	}
}

func TestMaterialIgnoresSamplingNoise(t *testing.T) {
	cpuA, cpuB := 10.0, 19.9
	loadA, loadB := 1.0, 1.49
	memA, memB := uint64(1<<30), uint64(1<<30)+255<<20
	idleA, idleB := uint64(61), uint64(121)
	a := Info{CPUUsagePercent: &cpuA, LoadAverage1m: &loadA, MemoryUsedBytes: &memA, IdleSeconds: &idleA}
	b := Info{CPUUsagePercent: &cpuB, LoadAverage1m: &loadB, MemoryUsedBytes: &memB, IdleSeconds: &idleB}
	if Material(a, b) {
		t.Fatal("small metric movements sent a frame")
	}
	cpuB = 20
	if !Material(a, b) {
		t.Fatal("ten-point CPU change suppressed")
	}
	cpuB = 10
	memB = memA + (256 << 20)
	if !Material(a, b) {
		t.Fatal("significant memory change suppressed")
	}
	memB = memA
	idleB = 0
	if !Material(a, b) {
		t.Fatal("owner activity transition suppressed")
	}
	b = a
	b.CPUUsagePercent = nil
	if !Material(a, b) {
		t.Fatal("metric availability transition suppressed")
	}
}

func TestLimitedOutputRejectsWritesPastCap(t *testing.T) {
	var out limitedOutput
	if n, err := out.Write(make([]byte, 256<<10)); err != nil || n != 256<<10 {
		t.Fatalf("write at cap = %d, %v; want full write", n, err)
	}
	n, err := out.Write([]byte("x"))
	if err == nil || n != 0 {
		t.Fatalf("write past cap = %d, %v; want 0 and an error", n, err)
	}
	if out.Len() != 256<<10 {
		t.Fatalf("buffer grew past cap: %d", out.Len())
	}
}

func TestParseAvailableRejectsMalformedVMStat(t *testing.T) {
	const total = 1 << 30
	for name, out := range map[string]string{
		"missing page size":     "Pages free: 10.\nPages speculative: 2.\n",
		"missing speculative":   "page size of 16384 bytes\nPages free: 10.\n",
		"repeated free":         "page size of 16384 bytes\nPages free: 10.\nPages free: 10.\n",
		"repeated speculative":  "page size of 16384 bytes\nPages speculative: 2.\nPages speculative: 2.\n",
		"unsupported page":      "page size of 8192 bytes\nPages free: 10.\nPages speculative: 2.\n",
		"sum exceeds total":     "page size of 4096 bytes\nPages free: 262144.\nPages speculative: 262144.\n",
		"overflowing page size": "page size of 99999999999999999999 bytes\nPages free: 1.\nPages speculative: 1.\n",
	} {
		if got := parseAvailable([]byte(out), total); got != nil {
			t.Errorf("%s: parseAvailable = %d, want nil", name, *got)
		}
	}
}

func TestBytesChangedIsSymmetricAndInclusive(t *testing.T) {
	a, b := uint64(100), uint64(150)
	if !bytesChanged(&a, &b, 50) || !bytesChanged(&b, &a, 50) {
		t.Fatal("a difference equal to the threshold must count as changed in both directions")
	}
	if bytesChanged(&a, &b, 51) || bytesChanged(&b, &a, 51) {
		t.Fatal("a difference below the threshold must not count as changed")
	}
	if !bytesChanged(&a, nil, 1) || !bytesChanged(nil, &a, 1) || bytesChanged(nil, nil, 1) {
		t.Fatal("nil handling: only a nil/non-nil mismatch is a change")
	}
}

func TestFloatChangedThresholdAndNilHandling(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	cases := []struct {
		name string
		a, b *float64
		want bool
	}{
		{"both nil", nil, nil, false},
		{"nil to value", nil, f(1), true},
		{"value to nil", f(1), nil, true},
		{"below threshold", f(10), f(10.4), false},
		{"at threshold is inclusive", f(10), f(10.5), true},
		{"drop is symmetric", f(10.5), f(10), true},
	}
	for _, c := range cases {
		if got := floatChanged(c.a, c.b, 0.5); got != c.want {
			t.Errorf("%s: floatChanged = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestIdleChangedOnlyAtSixtySecondBoundary(t *testing.T) {
	u := func(v uint64) *uint64 { return &v }
	cases := []struct {
		name string
		a, b *uint64
		want bool
	}{
		{"both nil", nil, nil, false},
		{"nil to value", nil, u(5), true},
		{"value to nil", u(5), nil, true},
		{"same side, active", u(1), u(59), false},
		{"same side, idle", u(60), u(9000), false},
		{"crosses into idle", u(59), u(60), true},
		{"crosses back to active", u(300), u(0), true},
	}
	for _, c := range cases {
		if got := idleChanged(c.a, c.b); got != c.want {
			t.Errorf("%s: idleChanged = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestCollectLiveIsNoOpOffDarwin(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("darwin collects live metrics through its tools")
	}
	calls := 0
	c := &Collector{Run: func(context.Context, string, ...string) ([]byte, error) {
		calls++
		return nil, errors.New("must not run")
	}}
	info := Info{MemoryBytes: 1 << 30}
	c.collectLive(context.Background(), &info)
	if calls != 0 {
		t.Fatal("collectLive ran darwin-only tools off darwin", calls)
	}
	if info.MemoryBytes != 1<<30 || info.CPUUsagePercent != nil || info.MemoryUsedBytes != nil ||
		info.MemoryAvailableBytes != nil || info.IdleSeconds != nil || info.LoadAverage1m != nil ||
		info.LastTimeMachineBackupAt != "" {
		t.Fatal("collectLive modified info off darwin", info)
	}
}

func TestParseBackupSuffixFutureAndUTC(t *testing.T) {
	at := time.Date(2025, 1, 2, 3, 4, 5, 0, time.Local)
	stamp := at.Format("2006-01-02-150405")
	want := at.UTC().Format(time.RFC3339)
	for _, in := range []string{stamp, stamp + ".backup", "/Volumes/x/Backups.backupdb/Mac/" + stamp + ".backup\n"} {
		if got := parseBackup([]byte(in)); got != want {
			t.Errorf("parseBackup(%q) = %q, want %q", in, got, want)
		}
	}
	future := time.Now().Add(time.Hour).Format("2006-01-02-150405")
	if got := parseBackup([]byte(future)); got != "" {
		t.Errorf("future backup timestamp accepted: %q", got)
	}
	if got := parseBackup(nil); got != "" {
		t.Errorf("empty input accepted: %q", got)
	}
}

func TestIdlePatternMatchesOnlyBareHIDIdleTimeLine(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"indented line", "  \"HIDIdleTime\" = 42\n", "42"},
		{"other key ignored", "  \"HIDIdleTimeX\" = 42\n", ""},
		{"non-numeric ignored", "  \"HIDIdleTime\" = abc\n", ""},
		{"trailing junk ignored", "  \"HIDIdleTime\" = 42 extra\n", ""},
		{"more than 20 digits ignored", "  \"HIDIdleTime\" = 123456789012345678901\n", ""},
	}
	for _, tc := range cases {
		m := idlePattern.FindSubmatch([]byte(tc.in))
		got := ""
		if len(m) == 2 {
			got = string(m[1])
		}
		if got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

func TestParseCPUBoundariesAndMalformedIdle(t *testing.T) {
	if got := parseCPU([]byte("CPU usage: 0.0% user, 0.0% sys, 100.0% idle")); got == nil || *got != 0 {
		t.Fatalf("fully idle CPU should be 0%% usage, got %v", got)
	}
	if got := parseCPU([]byte("CPU usage: 50.0% user, 50.0% sys, 0.0% idle")); got == nil || *got != 100 {
		t.Fatalf("fully busy CPU should be 100%% usage, got %v", got)
	}
	// The pattern accepts "1.2.3" as a number; ParseFloat must reject it
	// rather than report a bogus reading.
	if got := parseCPU([]byte("CPU usage: 1% user, 2% sys, 1.2.3% idle")); got != nil {
		t.Fatalf("malformed idle value accepted: %v", *got)
	}
	// A negative idle cannot match the pattern at all.
	if parseCPU([]byte("CPU usage: 1% user, 2% sys, -5% idle")) != nil {
		t.Fatal("negative idle accepted")
	}
}
