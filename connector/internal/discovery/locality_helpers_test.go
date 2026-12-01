package discovery

import (
	"net/netip"
	"testing"
)

func TestLocalityRankOrdersClosestFirstAndUnknownLast(t *testing.T) {
	order := []Locality{LocalitySameLink, LocalityLAN, LocalityWAN, LocalityUnknown}
	for i := 1; i < len(order); i++ {
		if order[i-1].rank() >= order[i].rank() {
			t.Fatalf("rank(%v)=%d should be below rank(%v)=%d", order[i-1], order[i-1].rank(), order[i], order[i].rank())
		}
	}
	if got := Locality(200).rank(); got != LocalityUnknown.rank() {
		t.Fatalf("out-of-range locality rank = %d, want unknown rank %d", got, LocalityUnknown.rank())
	}
}

func TestCloserKeepsTheNearerLocalityAndFirstOnTie(t *testing.T) {
	cases := []struct{ a, b, want Locality }{
		{LocalityWAN, LocalityLAN, LocalityLAN},
		{LocalityLAN, LocalityWAN, LocalityLAN},
		{LocalityUnknown, LocalityWAN, LocalityWAN},
		{LocalitySameLink, LocalityUnknown, LocalitySameLink},
		{LocalityLAN, LocalityLAN, LocalityLAN},
	}
	for _, c := range cases {
		if got := closer(c.a, c.b); got != c.want {
			t.Errorf("closer(%v,%v) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestAppendAddressRejectsInvalidDuplicateAndOverflow(t *testing.T) {
	a := netip.MustParseAddrPort("192.168.1.5:7000")
	list := appendAddress(nil, a)
	if len(list) != 1 || list[0] != a {
		t.Fatalf("first append = %v", list)
	}
	if got := appendAddress(list, a); len(got) != 1 {
		t.Fatalf("duplicate was appended: %v", got)
	}
	if got := appendAddress(list, netip.AddrPort{}); len(got) != 1 {
		t.Fatalf("invalid address was appended: %v", got)
	}
	if got := appendAddress(list, netip.AddrPortFrom(a.Addr(), 0)); len(got) != 1 {
		t.Fatalf("port-zero address was appended: %v", got)
	}
	full := make([]netip.AddrPort, 0, 16)
	for i := 0; i < 16; i++ {
		full = append(full, netip.AddrPortFrom(netip.AddrFrom4([4]byte{10, 0, 0, byte(i + 1)}), 7000))
	}
	if got := appendAddress(full, netip.MustParseAddrPort("10.9.9.9:7000")); len(got) != 16 {
		t.Fatalf("list grew past the 16 cap: %d", len(got))
	}
}
