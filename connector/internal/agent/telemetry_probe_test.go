package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const (
	probeIoreg  = "/usr/sbin/ioreg -r -c IOHIDSystem -d 1"
	probeVMStat = "/usr/bin/vm_stat"
	probeSysctl = "/usr/sbin/sysctl -n hw.memsize"
)

// fakeProbe makes MacProbe run its darwin path against canned tool output;
// a command missing from tools fails as an unavailable tool would.
func fakeProbe(t *testing.T, tools map[string]string) {
	t.Helper()
	oldGOOS, oldDiag := probeGOOS, probeDiagnostic
	probeGOOS = "darwin"
	probeDiagnostic = func(_ context.Context, path string, args ...string) ([]byte, error) {
		out, ok := tools[strings.Join(append([]string{path}, args...), " ")]
		if !ok {
			return nil, errors.New("telemetry unavailable")
		}
		return []byte(out), nil
	}
	t.Cleanup(func() { probeGOOS, probeDiagnostic = oldGOOS, oldDiag })
}

func goodProbeTools() map[string]string {
	return map[string]string{
		probeIoreg:  "    {\n      \"HIDIdleTime\" = 600000000000\n    }\n",
		probeVMStat: "Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free: 1000.\nPages speculative: 24.\n",
		probeSysctl: "17179869184\n",
	}
}

func TestMacProbeReadsDarwinTools(t *testing.T) {
	fakeProbe(t, goodProbeTools())
	got := MacProbe(300)(context.Background())
	want := Telemetry{Known: true, OwnerActive: false, IdleSeconds: 600, TotalMemoryBytes: 16 << 30, AvailableMemoryBytes: 1024 * 16384}
	if got != want {
		t.Fatalf("probe = %+v, want %+v", got, want)
	}
}

// The owner counts as away only once idle time reaches the threshold.
func TestMacProbeIdleThresholdBoundary(t *testing.T) {
	fakeProbe(t, goodProbeTools())
	if got := MacProbe(601)(context.Background()); !got.Known || !got.OwnerActive {
		t.Fatalf("idle 600s under a 601s threshold must be active: %+v", got)
	}
	if got := MacProbe(600)(context.Background()); !got.Known || got.OwnerActive {
		t.Fatalf("idle 600s at a 600s threshold must be away: %+v", got)
	}
}

// Any missing tool or unusable reading must yield an unknown reading with the
// owner treated as active, never a partial or zeroed "away" result.
func TestMacProbeFailsSafeOnBadReadings(t *testing.T) {
	cases := map[string]func(map[string]string){
		"ioreg unavailable":      func(m map[string]string) { delete(m, probeIoreg) },
		"vm_stat unavailable":    func(m map[string]string) { delete(m, probeVMStat) },
		"sysctl unavailable":     func(m map[string]string) { delete(m, probeSysctl) },
		"idle missing":           func(m map[string]string) { m[probeIoreg] = "{}\n" },
		"memory stats malformed": func(m map[string]string) { m[probeVMStat] = "Pages free: lots\n" },
		"memsize not a number":   func(m map[string]string) { m[probeSysctl] = "16 GB\n" },
		"memsize below 256 MiB":  func(m map[string]string) { m[probeSysctl] = "268435455\n" },
		"memsize above 1 TiB":    func(m map[string]string) { m[probeSysctl] = "1099511627777\n" },
		"available exceeds total": func(m map[string]string) {
			// 20,024 pages of 16 KiB is ~313 MiB free, over a 256 MiB total.
			m[probeVMStat] = "Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free: 20000.\nPages speculative: 24.\n"
			m[probeSysctl] = "268435456\n"
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			tools := goodProbeTools()
			mutate(tools)
			fakeProbe(t, tools)
			if got := MacProbe(300)(context.Background()); got != (Telemetry{OwnerActive: true}) {
				t.Fatalf("probe = %+v, want an unknown reading with the owner active", got)
			}
		})
	}
}

func TestMacProbeAcceptsMemoryBoundsInclusive(t *testing.T) {
	for _, mem := range []string{"268435456", "1099511627776"} {
		tools := goodProbeTools()
		tools[probeSysctl] = mem + "\n"
		fakeProbe(t, tools)
		if got := MacProbe(300)(context.Background()); !got.Known {
			t.Fatalf("memsize %s must be accepted: %+v", mem, got)
		}
	}
}
