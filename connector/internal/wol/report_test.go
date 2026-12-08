package wol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"testing"
)

func TestReportInterfaces(t *testing.T) {
	cases := []struct {
		name string
		rep  Report
		want int
	}{
		{"empty report", Report{}, 0},
		{
			"sent on one interface",
			Report{Attempts: []Attempt{{Interface: "en0", Packets: 2}}},
			1,
		},
		{
			"limited broadcasts are not counted",
			Report{Attempts: []Attempt{{Interface: "en0", Packets: 2, Limited: true}}},
			0,
		},
		{
			"interface with no packets is not counted",
			Report{Attempts: []Attempt{{Interface: "en0", Packets: 0, Error: "boom"}}},
			0,
		},
		{
			"counts directed attempts only, across interfaces",
			Report{Attempts: []Attempt{
				{Interface: "en0", Packets: 2},
				{Interface: "en0", Packets: 2, Limited: true},
				{Interface: "en1", Packets: 1},
				{Interface: "utun3", Packets: 0},
			}},
			2,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.rep.Interfaces(); got != tc.want {
				t.Fatalf("Interfaces() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestMaskMAC(t *testing.T) {
	if got := MaskMAC(net.HardwareAddr{0x3c, 0x22, 0xfb, 0x01, 0x02, 0x03}); got != "xx:xx:xx:01:02:03" {
		t.Fatalf("MaskMAC = %q", got)
	}
	if got := MaskMAC(net.HardwareAddr{1, 2, 3}); got != "invalid" {
		t.Fatalf("MaskMAC(short) = %q, want invalid", got)
	}
}

func TestSetTraceReceivesReport(t *testing.T) {
	t.Cleanup(func() { SetTrace(nil) })
	var got []Report
	SetTrace(func(r Report) { got = append(got, r) })
	emitTrace(Report{MACs: []string{"xx:xx:xx:01:02:03"}})
	if len(got) != 1 || len(got[0].MACs) != 1 {
		t.Fatalf("trace got %v", got)
	}
	SetTrace(nil)
	emitTrace(Report{}) // no callback registered: must not panic
	if len(got) != 1 {
		t.Fatalf("trace fired after being cleared: %v", got)
	}
}

func TestPrefixKeysCapped(t *testing.T) {
	var prefixes []string
	for i := 0; i < MaxPrefixKeys+5; i++ {
		prefixes = append(prefixes, fmt.Sprintf("10.%d.0.0/24", i))
	}
	keys := PrefixKeys(prefixes)
	if len(keys) != MaxPrefixKeys {
		t.Fatalf("got %d keys, want cap %d", len(keys), MaxPrefixKeys)
	}
	if !sort.StringsAreSorted(keys) {
		t.Fatal("keys not sorted")
	}
}

func TestPrefixKeysDedupeAndOrder(t *testing.T) {
	a := PrefixKeys([]string{"192.168.1.0/24", "10.0.0.0/8", "192.168.1.0/24"})
	b := PrefixKeys([]string{"10.0.0.0/8", "192.168.1.0/24"})
	if len(a) != 2 || fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatalf("duplicates/order changed keys: %v vs %v", a, b)
	}
	if got := PrefixKeys(nil); got == nil || len(got) != 0 {
		t.Fatalf("PrefixKeys(nil) = %#v, want empty non-nil slice", got)
	}
	if k := PrefixKeys([]string{"10.0.0.0/8"}); len(k[0]) != 64 {
		t.Fatalf("key %q is not a sha256 hex digest", k[0])
	}
}

func TestParseOversizedInput(t *testing.T) {
	big := bytes.Repeat([]byte(" womp 1\n"), 40000)
	if got := ParseWomp(big); got != WakeUnknown {
		t.Fatalf("ParseWomp(oversized) = %q, want unknown", got)
	}
	if got := ParseHardwarePorts(big); got != nil {
		t.Fatalf("ParseHardwarePorts(oversized) = %v, want nil", got)
	}
}

// `nexal wake --mac` prints the report's attempts and skipped lists verbatim, so
// an empty one must encode as [] rather than null.
func TestSendDetailedReportListsAreNeverNull(t *testing.T) {
	mac, _ := ParseMAC("3c:22:fb:01:02:03")
	check := func(t *testing.T, rep Report) {
		t.Helper()
		for name, v := range map[string]any{"attempts": rep.Attempts, "skipped": rep.Skipped} {
			b, err := json.Marshal(v)
			if err != nil || bytes.HasPrefix(b, []byte("null")) {
				t.Errorf("%s encodes as %s (err %v); want a JSON array", name, b, err)
			}
		}
	}
	t.Run("sent with nothing skipped", func(t *testing.T) {
		withFakes(t, []ifaceV4{{Name: "en0", Flags: net.FlagUp | net.FlagBroadcast,
			Prefix: netip.MustParsePrefix("192.168.1.23/24")}}, nil, &fakeUDP{})
		rep, err := SendDetailed([]net.HardwareAddr{mac})
		if err != nil || len(rep.Skipped) != 0 || len(rep.Attempts) == 0 {
			t.Fatalf("SendDetailed = %+v, %v; want attempts and no skipped interface", rep, err)
		}
		check(t, rep)
	})
	t.Run("refused before any interface is read", func(t *testing.T) {
		rep, err := SendDetailed(nil)
		if err == nil {
			t.Fatal("SendDetailed(nil) succeeded")
		}
		check(t, rep)
	})
}
