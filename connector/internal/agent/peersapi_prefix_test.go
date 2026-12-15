package agent

import (
	"net"
	"net/netip"
	"testing"
)

// interfacePrefix is the per-address step of localReachableSet. It is tested on its
// own because the real interface list differs on every machine that runs the suite.
func TestInterfacePrefixMasksAndNormalizes(t *testing.T) {
	for name, tc := range map[string]struct {
		addr net.Addr
		want string
	}{
		"ipv4 host bits are masked off": {
			&net.IPNet{IP: net.ParseIP("192.168.1.37"), Mask: net.CIDRMask(24, 32)}, "192.168.1.0/24",
		},
		"ipv4 in 4-byte form": {
			&net.IPNet{IP: net.IPv4(10, 1, 2, 3).To4(), Mask: net.CIDRMask(16, 32)}, "10.1.0.0/16",
		},
		"ipv4-mapped address with a 128-bit mask stays ipv4": {
			&net.IPNet{IP: net.ParseIP("10.0.0.9"), Mask: net.CIDRMask(120, 128)}, "10.0.0.0/24",
		},
		"ipv6": {
			&net.IPNet{IP: net.ParseIP("fd00:1234::9"), Mask: net.CIDRMask(64, 128)}, "fd00:1234::/64",
		},
	} {
		got, ok := interfacePrefix(tc.addr)
		if !ok || got != netip.MustParsePrefix(tc.want) {
			t.Errorf("%s: got %v ok=%v, want %s", name, got, ok, tc.want)
		}
	}
}

func TestInterfacePrefixRefusesUnusableAddresses(t *testing.T) {
	for name, addr := range map[string]net.Addr{
		"not an IPNet":          &net.IPAddr{IP: net.ParseIP("192.168.1.5")},
		"ipv4 /0":               &net.IPNet{IP: net.ParseIP("192.168.1.5"), Mask: net.CIDRMask(0, 32)},
		"ipv6 /0":               &net.IPNet{IP: net.ParseIP("fd00::1"), Mask: net.CIDRMask(0, 128)},
		"mapped ipv4 /96":       &net.IPNet{IP: net.ParseIP("10.0.0.9"), Mask: net.CIDRMask(96, 128)},
		"mapped ipv4 under /96": &net.IPNet{IP: net.ParseIP("10.0.0.9"), Mask: net.CIDRMask(64, 128)},
		"non-canonical mask":    &net.IPNet{IP: net.ParseIP("192.168.1.5"), Mask: net.IPv4Mask(255, 0, 255, 0)},
		"malformed ip":          &net.IPNet{IP: net.IP{1, 2, 3}, Mask: net.CIDRMask(24, 32)},
	} {
		if p, ok := interfacePrefix(addr); ok {
			t.Errorf("%s: accepted as %v", name, p)
		}
	}
}
