package sysinfo

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
)

// asDarwin makes Collect take its darwin tool paths on any build host.
func asDarwin(t *testing.T) {
	t.Helper()
	old := goos
	goos = "darwin"
	t.Cleanup(func() { goos = old })
}

// fakeTools answers each darwin tool by its command line ("name arg ..."). A
// command with no entry fails, as a missing tool would.
type fakeTools map[string]struct {
	out []byte
	err error
}

func (f fakeTools) run(_ context.Context, name string, args ...string) ([]byte, error) {
	r, ok := f[strings.Join(append([]string{name}, args...), " ")]
	if !ok {
		return nil, errors.New("not available")
	}
	return r.out, r.err
}

const fakeStaticSysctl = "/usr/sbin/sysctl machdep.cpu.brand_string hw.ncpu hw.perflevel0.physicalcpu hw.perflevel1.physicalcpu hw.memsize"

// On macOS Collect assembles Info from sysctl, scutil, sw_vers, system_profiler,
// pmset, top, vm_stat, ioreg and tmutil. Each value lands in its own field, and
// used memory is the total less what vm_stat reports free and speculative.
func TestCollectReadsDarwinTools(t *testing.T) {
	asDarwin(t)
	const memory = 1 << 30
	tools := fakeTools{
		fakeStaticSysctl:                               {out: []byte("machdep.cpu.brand_string: Apple M2\nhw.ncpu: 8\nhw.perflevel0.physicalcpu: 4\nhw.perflevel1.physicalcpu: 4\nhw.memsize: 1073741824\n")},
		"/usr/sbin/scutil --get ComputerName":          {out: []byte("Studio Mac\n")},
		"/usr/bin/sw_vers":                             {out: []byte("ProductName:\tmacOS\nProductVersion:\t15.2\nBuildVersion:\t24C101\n")},
		"/usr/sbin/system_profiler SPHardwareDataType": {out: []byte("      Model Name: Mac mini\n      Chip: Apple M9\n      Serial Number (system): ABCD1234EF\n")},
		"/usr/bin/pmset -g therm":                      {out: []byte("Note: No thermal warning level has been recorded\n")},
		"/usr/bin/pmset -g batt":                       {out: []byte("Now drawing from 'AC Power'\n")},
		"/usr/sbin/sysctl -n vm.loadavg":               {out: []byte("{ 1.50 1.25 0.75 }\n")},
		"/usr/bin/top -l 2 -s 1 -n 0":                  {out: []byte("CPU usage: 1.0% user, 1.0% sys, 98.0% idle\nCPU usage: 10.0% user, 15.0% sys, 75.0% idle\n")},
		"/usr/bin/vm_stat":                             {out: []byte("Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free: 10.\nPages speculative: 2.\n")},
		"/usr/sbin/ioreg -r -c IOHIDSystem -d 1":       {out: []byte("    \"HIDIdleTime\" = 42000000000\n")},
	}
	c := &Collector{Run: tools.run}
	info := c.Collect(context.Background())

	if info.Chip != "Apple M2" || info.Cores != 8 || info.PerformanceCores != 4 || info.EfficiencyCores != 4 || info.MemoryBytes != memory {
		t.Fatalf("sysctl fields = chip %q cores %d/%d/%d memory %d", info.Chip, info.Cores, info.PerformanceCores, info.EfficiencyCores, info.MemoryBytes)
	}
	if info.Name != "Studio Mac" || info.OS != "macOS 15.2 (24C101)" || info.Model != "Mac mini" || info.Serial != "ABCD1234EF" {
		t.Fatalf("identity fields = name %q OS %q model %q serial %q", info.Name, info.OS, info.Model, info.Serial)
	}
	if info.Thermal != ThermalNominal {
		t.Fatalf("Thermal = %q, want %q", info.Thermal, ThermalNominal)
	}
	if info.LoadAverage1m == nil || *info.LoadAverage1m != 1.5 || *info.LoadAverage5m != 1.25 || *info.LoadAverage15m != 0.75 {
		t.Fatalf("load averages not read: %v %v %v", info.LoadAverage1m, info.LoadAverage5m, info.LoadAverage15m)
	}
	if info.CPUUsagePercent == nil || *info.CPUUsagePercent != 25 {
		t.Fatalf("CPUUsagePercent = %v, want 25 from the last top sample", info.CPUUsagePercent)
	}
	const available = 12 * 16384
	if info.MemoryAvailableBytes == nil || *info.MemoryAvailableBytes != available ||
		info.MemoryUsedBytes == nil || *info.MemoryUsedBytes != memory-available {
		t.Fatalf("memory available %v used %v; want %d and %d", info.MemoryAvailableBytes, info.MemoryUsedBytes, available, memory-available)
	}
	if info.IdleSeconds == nil || *info.IdleSeconds != 42 {
		t.Fatalf("IdleSeconds = %v, want 42", info.IdleSeconds)
	}
	if info.LastTimeMachineBackupAt != "" {
		t.Fatalf("LastTimeMachineBackupAt = %q with tmutil unavailable", info.LastTimeMachineBackupAt)
	}
}

// sysctl exits non-zero when a key is missing (perflevels on Intel) yet prints
// the rest; that output is still used. system_profiler's Chip fills in only
// when sysctl named none, and a failed pmset reads as unknown thermal state.
func TestCollectDarwinToleratesPartialTools(t *testing.T) {
	asDarwin(t)
	tools := fakeTools{
		fakeStaticSysctl: {out: []byte("hw.ncpu: 6\nhw.memsize: 2147483648\n"), err: errors.New("exit status 1")},
		"/usr/sbin/system_profiler SPHardwareDataType": {out: []byte("      Chip: Apple M1\n      Serial Number (system): not-a-serial\n")},
	}
	info := (&Collector{Run: tools.run}).Collect(context.Background())
	if info.Cores != 6 || info.MemoryBytes != 2<<30 || info.Chip != "Apple M1" {
		t.Fatalf("partial sysctl = cores %d memory %d chip %q", info.Cores, info.MemoryBytes, info.Chip)
	}
	if info.Serial != "" || info.OS != "" || info.Name != "" {
		t.Fatalf("unavailable or invalid fields set: serial %q OS %q name %q", info.Serial, info.OS, info.Name)
	}
	if info.Thermal != ThermalUnknown {
		t.Fatalf("Thermal = %q with pmset failing, want %q", info.Thermal, ThermalUnknown)
	}
	if info.MemoryAvailableBytes != nil || info.MemoryUsedBytes != nil || info.CPUUsagePercent != nil || info.IdleSeconds != nil || info.LoadAverage1m != nil {
		t.Fatalf("live fields set with their tools unavailable: %+v", info)
	}
}

// With every tool failing and no sysctl output, the core count still comes
// from the Go runtime rather than reading as zero.
func TestCollectDarwinFallsBackToRuntimeCores(t *testing.T) {
	asDarwin(t)
	info := (&Collector{Run: fakeTools{}.run}).Collect(context.Background())
	if info.Cores != runtime.NumCPU() {
		t.Fatalf("Cores = %d, want runtime.NumCPU() %d", info.Cores, runtime.NumCPU())
	}
}
