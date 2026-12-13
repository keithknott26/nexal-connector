package lab

import (
	"net"
	"strconv"
	"testing"
)

// A zone may name an interface by name or by index; both spellings must
// resolve to the same interface's addresses, and a zone that names no
// interface here must yield no addresses rather than an error.
func TestInterfaceAddrsResolvesZoneByNameOrIndex(t *testing.T) {
	ifaces, err := net.Interfaces()
	if err != nil || len(ifaces) == 0 {
		t.Skip("no network interfaces visible")
	}
	iface := ifaces[0]
	byName, err := interfaceAddrs(iface.Name)
	if err != nil {
		t.Fatalf("by name: %v", err)
	}
	byIndex, err := interfaceAddrs(strconv.Itoa(iface.Index))
	if err != nil {
		t.Fatalf("by index: %v", err)
	}
	if len(byName) != len(byIndex) {
		t.Fatalf("name %q gave %v, index %d gave %v", iface.Name, byName, iface.Index, byIndex)
	}
	for i := range byName {
		if byName[i].String() != byIndex[i].String() {
			t.Fatalf("name %q gave %v, index %d gave %v", iface.Name, byName, iface.Index, byIndex)
		}
	}
}

func TestInterfaceAddrsUnknownZoneHasNoAddresses(t *testing.T) {
	for _, zone := range []string{"nexal-no-such-if0", "0", "-1", "2147483647"} {
		addrs, err := interfaceAddrs(zone)
		if err != nil || addrs != nil {
			t.Fatalf("zone %q: addrs %v err %v, want none", zone, addrs, err)
		}
	}
}
