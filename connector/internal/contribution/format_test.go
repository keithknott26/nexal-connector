package contribution

import (
	"strings"
	"testing"
)

func TestStateStringsAndUnknownFallback(t *testing.T) {
	power := map[PowerState]string{
		PowerUnknown: "unknown", PowerAC: "ac", PowerBattery: "battery", PowerState(99): "unknown",
	}
	for s, want := range power {
		if got := s.String(); got != want {
			t.Errorf("PowerState(%d).String() = %q, want %q", int(s), got, want)
		}
	}
	thermal := map[ThermalState]string{
		ThermalUnknown: "unknown", ThermalNominal: "nominal", ThermalThrottled: "throttled", ThermalState(99): "unknown",
	}
	for s, want := range thermal {
		if got := s.String(); got != want {
			t.Errorf("ThermalState(%d).String() = %q, want %q", int(s), got, want)
		}
	}
}

func TestJoinAndGibFormatting(t *testing.T) {
	joins := []struct {
		in   []string
		want string
	}{
		{nil, ""},
		{[]string{"a"}, "a"},
		{[]string{"a", "b"}, "a and b"},
		{[]string{"a", "b", "c"}, "a, b and c"},
		{[]string{"a", "b", "c", "d"}, "a, b, c and d"},
	}
	for _, c := range joins {
		if got := join(c.in); got != c.want {
			t.Errorf("join(%v) = %q, want %q", c.in, got, c.want)
		}
	}
	gibs := map[uint64]string{
		0:                  "0.0 GiB",
		1 << 30:            "1.0 GiB",
		10<<30 + 4<<28:     "11.0 GiB",
		(10 << 30) + 1<<29: "10.5 GiB",
	}
	for b, want := range gibs {
		if got := gib(b); got != want {
			t.Errorf("gib(%d) = %q, want %q", b, got, want)
		}
	}
}

// A host that stops donating at the floor comes to rest just under it, where one
// decimal place renders free space and the floor identically. The value must not
// read "10.0 GiB free of a 10.0 GiB floor" while the condition withholds.
func TestDiskConditionStatesShortfallWhenRoundingHidesIt(t *testing.T) {
	const floor = MinFreeDiskBytesDefault
	cases := []struct {
		name  string
		free  uint64
		wh    bool
		value string
	}{
		{"one byte short", floor - 1, true, "less than 1 MiB short of a 10.0 GiB floor"},
		{"exactly one MiB short", floor - 1<<20, true, "less than 1 MiB short of a 10.0 GiB floor"},
		{"rounds the shortfall up", floor - (1<<20 + 1), true, "2 MiB short of a 10.0 GiB floor"},
		{"forty MiB short", floor - 40<<20, true, "40 MiB short of a 10.0 GiB floor"},
		{"visibly short keeps the plain form", floor - 1<<30, true, "9.0 GiB free of a 10.0 GiB floor"},
		{"at the floor is not short", floor, false, "10.0 GiB free of a 10.0 GiB floor"},
		{"just above the floor is not short", floor + 1, false, "10.0 GiB free of a 10.0 GiB floor"},
	}
	for _, tc := range cases {
		c := diskCondition(Signals{DiskKnown: true, FreeDiskBytes: tc.free}, Policy{}, false)
		if c.Withholding != tc.wh || c.Value != tc.value {
			t.Errorf("%s: withholding=%v value=%q, want withholding=%v value=%q", tc.name, c.Withholding, c.Value, tc.wh, tc.value)
		}
		if c.Withholding && strings.HasPrefix(c.Value, gib(floor)+" free of a "+gib(floor)) {
			t.Errorf("%s: withholding value %q shows free space equal to the floor", tc.name, c.Value)
		}
	}
	// The measured volume is still named on the shortfall form.
	c := diskCondition(Signals{DiskKnown: true, FreeDiskBytes: floor - 1, DiskVolume: "/data"}, Policy{}, false)
	if want := "less than 1 MiB short of a 10.0 GiB floor on /data"; c.Value != want {
		t.Errorf("value = %q, want %q", c.Value, want)
	}
}
