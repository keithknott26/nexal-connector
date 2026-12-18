package wol

import (
	"net"
	"net/netip"
	"testing"
)

// The real systemInterfaces, run against this host: every entry must be a plain
// IPv4 address (never an IPv4-mapped IPv6 one, which Is4 would reject in
// usableReason and so drop a real port), carry the prefix length of its mask,
// and name and flag an interface from the table returned alongside it. Every
// IPv4 address the host reports must appear, so no interface is silently lost.
func TestSystemInterfacesReportsHostIPv4Config(t *testing.T) {
	v4, ifs, err := systemInterfaces()
	if err != nil {
		t.Skipf("host interfaces unavailable: %v", err)
	}
	byName := map[string]net.Interface{}
	for _, in := range ifs {
		byName[in.Name] = in
	}
	got := map[string]bool{}
	for _, e := range v4 {
		in, ok := byName[e.Name]
		if !ok {
			t.Errorf("%s: not in the interface table", e.Name)
			continue
		}
		if e.Flags != in.Flags {
			t.Errorf("%s: flags %v; want %v", e.Name, e.Flags, in.Flags)
		}
		if !e.Prefix.Addr().Is4() || e.Prefix.Bits() < 0 || e.Prefix.Bits() > 32 {
			t.Errorf("%s: prefix %v is not a plain IPv4 prefix", e.Name, e.Prefix)
		}
		got[e.Name+" "+e.Prefix.String()] = true
	}
	if len(v4) == 0 {
		t.Log("host reports no IPv4 addresses; only the table shape was checked")
	}
	for _, in := range ifs {
		addrs, err := in.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok || ipn.IP.To4() == nil {
				continue
			}
			ones, bits := ipn.Mask.Size()
			if bits != 32 {
				continue // a non-IPv4 mask is skipped by design
			}
			want := netip.PrefixFrom(netip.AddrFrom4([4]byte(ipn.IP.To4())), ones)
			if !got[in.Name+" "+want.String()] {
				t.Errorf("%s: host address %v missing from %v", in.Name, want, v4)
			}
		}
	}
}
