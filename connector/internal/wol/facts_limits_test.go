package wol

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"testing"
)

func TestCollectLocalInterfaceErrorReportsEmptyFacts(t *testing.T) {
	withFakes(t, nil, nil, &fakeUDP{})
	systemInterfaces = func() ([]ifaceV4, []net.Interface, error) { return nil, nil, errors.New("boom") }
	f := CollectLocal(context.Background())
	if f.MACs == nil || len(f.MACs) != 0 || f.Prefixes == nil || len(f.Prefixes) != 0 {
		t.Fatalf("MACs=%#v Prefixes=%#v; want empty non-nil slices", f.MACs, f.Prefixes)
	}
	if len(f.Addresses) != 0 || f.LANKey != "" {
		t.Fatalf("Addresses=%v LANKey=%q; want none", f.Addresses, f.LANKey)
	}
	if f.WakeForNetwork == "" {
		t.Fatal("WakeForNetwork must never be empty")
	}
}

func TestCollectLocalCapsMACsAndAddresses(t *testing.T) {
	up := net.FlagUp | net.FlagBroadcast
	var raw []net.Interface
	var v4 []ifaceV4
	for i := 0; i < MaxMACs+4; i++ {
		name := fmt.Sprintf("en%d", i)
		raw = append(raw, net.Interface{Name: name, Flags: up, HardwareAddr: net.HardwareAddr{0x3c, 0x22, 0xfb, 1, 2, byte(i + 1)}})
		v4 = append(v4, ifaceV4{Name: name, Flags: up, Prefix: netip.MustParsePrefix(fmt.Sprintf("192.168.%d.5/24", i+1))})
	}
	withFakes(t, v4, raw, &fakeUDP{})
	f := CollectLocal(context.Background())
	if len(f.MACs) != MaxMACs {
		t.Fatalf("len(MACs) = %d, want cap %d", len(f.MACs), MaxMACs)
	}
	if f.MACs[0] != "3c:22:fb:01:02:01" || f.MACs[MaxMACs-1] != fmt.Sprintf("3c:22:fb:01:02:%02x", MaxMACs) {
		t.Fatalf("cap must keep the lowest sorted MACs, got %v", f.MACs)
	}
	if len(f.Addresses) != MaxLANAddresses {
		t.Fatalf("len(Addresses) = %d, want cap %d", len(f.Addresses), MaxLANAddresses)
	}
	if len(f.Prefixes) != MaxMACs+4 {
		t.Fatalf("Prefixes = %d, want all %d (only MACs/addresses are capped)", len(f.Prefixes), MaxMACs+4)
	}
}

// The address cap must not depend on the order the system lists interfaces in:
// the agent re-reports wake info whenever the list changes.
func TestCollectLocalAddressCapIgnoresInterfaceOrder(t *testing.T) {
	up := net.FlagUp | net.FlagBroadcast
	var raw []net.Interface
	var v4 []ifaceV4
	for i := 0; i < MaxLANAddresses+4; i++ {
		name := fmt.Sprintf("en%d", i)
		raw = append(raw, net.Interface{Name: name, Flags: up, HardwareAddr: net.HardwareAddr{0x3c, 0x22, 0xfb, 1, 2, byte(i + 1)}})
		v4 = append(v4, ifaceV4{Name: name, Flags: up, Prefix: netip.MustParsePrefix(fmt.Sprintf("10.0.%d.5/24", i+1))})
	}
	// The same address listed twice must be reported once.
	v4 = append(v4, v4[0])
	withFakes(t, v4, raw, &fakeUDP{})
	forward := CollectLocal(context.Background()).Addresses

	reversed := append([]ifaceV4(nil), v4...)
	slices.Reverse(reversed)
	systemInterfaces = func() ([]ifaceV4, []net.Interface, error) { return reversed, raw, nil }
	backward := CollectLocal(context.Background()).Addresses

	if len(forward) != MaxLANAddresses || !slices.Equal(forward, backward) {
		t.Fatalf("addresses depend on interface order:\n forward  %v\n backward %v", forward, backward)
	}
	if !slices.IsSorted(forward) || len(slices.Compact(slices.Clone(forward))) != len(forward) {
		t.Fatalf("addresses must be sorted and distinct, got %v", forward)
	}
}

// MACs read from the hardware-port list (networksetup on macOS) join the
// interface MACs: one already seen on an interface is reported once, and one
// the interface table does not show (a port that is powered off) is added in
// sorted position.
func TestCollectLocalMergesHardwarePortMACs(t *testing.T) {
	up := net.FlagUp | net.FlagBroadcast
	raw := []net.Interface{{Name: "en0", Flags: up, HardwareAddr: net.HardwareAddr{0x3c, 0x22, 0xfb, 1, 2, 3}}}
	v4 := []ifaceV4{{Name: "en0", Flags: up, Prefix: netip.MustParsePrefix("192.168.1.23/24")}}
	withFakes(t, v4, raw, &fakeUDP{})
	systemHardwarePorts = func(context.Context) []string {
		return []string{"3c:22:fb:01:02:09", "3c:22:fb:01:02:03", "3c:22:fb:01:02:01"}
	}
	f := CollectLocal(context.Background())
	want := []string{"3c:22:fb:01:02:01", "3c:22:fb:01:02:03", "3c:22:fb:01:02:09"}
	if !slices.Equal(f.MACs, want) {
		t.Fatalf("MACs = %v, want %v", f.MACs, want)
	}
}
