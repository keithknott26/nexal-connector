package discovery

import (
	"net"
	"net/netip"
	"testing"
)

// linkPrefix is the per-address step of LocalLinkView, tested on its own because
// the real interface list differs on every machine that runs the suite.
func TestLinkPrefixKeepsRealMaskLengths(t *testing.T) {
	for name, tc := range map[string]struct {
		addr net.Addr
		want string
	}{
		"ipv4": {
			&net.IPNet{IP: net.ParseIP("192.168.4.37"), Mask: net.CIDRMask(24, 32)}, "192.168.4.0/24",
		},
		"ipv4 in 4-byte form": {
			&net.IPNet{IP: net.IPv4(10, 1, 2, 3).To4(), Mask: net.CIDRMask(16, 32)}, "10.1.0.0/16",
		},
		"ipv4-mapped address with a 128-bit mask stays ipv4": {
			&net.IPNet{IP: net.ParseIP("10.0.0.9"), Mask: net.CIDRMask(120, 128)}, "10.0.0.0/24",
		},
		"ipv6": {
			&net.IPNet{IP: net.ParseIP("fd00:1::9"), Mask: net.CIDRMask(64, 128)}, "fd00:1::/64",
		},
	} {
		got, ok := linkPrefix(tc.addr)
		if !ok || got.Masked() != netip.MustParsePrefix(tc.want) {
			t.Errorf("%s: got %v ok=%v, want %s", name, got, ok, tc.want)
		}
	}
}

// A non-canonical mask reports size 0; before linkPrefix existed it became
// 0.0.0.0/0 and classified every IPv4 address on the internet as link-attached.
func TestLinkPrefixRefusesPrefixesThatWouldCoverEverything(t *testing.T) {
	for name, addr := range map[string]net.Addr{
		"not an IPNet":          &net.IPAddr{IP: net.ParseIP("192.168.4.5")},
		"ipv4 /0":               &net.IPNet{IP: net.ParseIP("192.168.4.5"), Mask: net.CIDRMask(0, 32)},
		"ipv6 /0":               &net.IPNet{IP: net.ParseIP("fd00::1"), Mask: net.CIDRMask(0, 128)},
		"mapped ipv4 /96":       &net.IPNet{IP: net.ParseIP("10.0.0.9"), Mask: net.CIDRMask(96, 128)},
		"mapped ipv4 under /96": &net.IPNet{IP: net.ParseIP("10.0.0.9"), Mask: net.CIDRMask(64, 128)},
		"non-canonical mask":    &net.IPNet{IP: net.ParseIP("192.168.4.5"), Mask: net.IPv4Mask(255, 0, 255, 0)},
		"malformed ip":          &net.IPNet{IP: net.IP{1, 2, 3}, Mask: net.CIDRMask(24, 32)},
	} {
		if p, ok := linkPrefix(addr); ok {
			t.Errorf("%s: accepted as %v", name, p)
		}
	}
	view := NewLinkView(nil)
	if p, ok := linkPrefix(&net.IPNet{IP: net.ParseIP("192.168.4.5"), Mask: net.IPv4Mask(255, 0, 255, 0)}); ok {
		view = NewLinkView([]netip.Prefix{p})
	}
	if view.Classify(netip.MustParseAddr("93.184.216.34"), false) != LocalityWAN {
		t.Fatal("a non-canonical interface mask made a public address look local")
	}
}
