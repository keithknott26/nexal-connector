package sysinfo

import (
	"context"
	"errors"
	"runtime"
	"testing"
)

// Off macOS (a Linux storage server) Collect must not run any of the darwin
// tools (sysctl, scutil, sw_vers, system_profiler, pmset): the static part
// comes from the Go runtime alone, and thermal and battery stay absent rather
// than being reported as "unknown".
func TestCollectRunsNoDarwinToolsOffDarwin(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("darwin reads its details through its tools")
	}
	var ran []string
	c := &Collector{Run: func(_ context.Context, name string, _ ...string) ([]byte, error) {
		ran = append(ran, name)
		return nil, errors.New("must not run")
	}}
	info := c.Collect(context.Background())
	if len(ran) != 0 {
		t.Fatalf("Collect ran darwin-only tools off darwin: %v", ran)
	}
	if info.OS != runtime.GOOS || info.Cores != runtime.NumCPU() {
		t.Fatalf("static info = OS %q, cores %d; want %q, %d", info.OS, info.Cores, runtime.GOOS, runtime.NumCPU())
	}
	if info.Thermal != "" || info.BatteryPercent != 0 || info.BatteryState != "" ||
		info.Chip != "" || info.Model != "" || info.Serial != "" || info.Name != "" {
		t.Fatalf("darwin-only fields set off darwin: %+v", info)
	}
	if info.ReportedAt == "" {
		t.Fatal("ReportedAt not stamped")
	}
}
