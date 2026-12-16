package lab

import (
	"net"
	"strconv"
	"testing"
)

// A zoned link-local endpoint is labelled by the interface its zone names,
// using the same connection-type rules as collected addresses.
func TestZonedLabelUsesTheZoneInterface(t *testing.T) {
	ip := net.ParseIP("fe80::1")
	ports := map[string]string{"en0": "Ethernet", "bridge0": "Thunderbolt Bridge"}
	cases := map[string]string{
		"en0":     "fe80::1%en0 | Ethernet (wired) | en0 | Ethernet",
		"bridge0": "fe80::1%bridge0 | Thunderbolt bridge | bridge0 | Thunderbolt Bridge",
		"en9":     "fe80::1%en9 | Unknown connection type | en9",
	}
	for iface, want := range cases {
		if got := zonedLabel(ip, iface, ports); got != want {
			t.Fatalf("%s: got %q, want %q", iface, got, want)
		}
	}
}

func TestZoneInterfaceNameResolvesNameOrIndex(t *testing.T) {
	for _, zone := range []string{"nexal-no-such-if0", "0", "-1", "2147483647", ""} {
		if got := zoneInterfaceName(zone); got != "" {
			t.Fatalf("zone %q resolved to %q", zone, got)
		}
	}
	ifaces, err := net.Interfaces()
	if err != nil || len(ifaces) == 0 {
		t.Skip("no network interfaces visible")
	}
	iface := ifaces[0]
	if got := zoneInterfaceName(iface.Name); got != iface.Name {
		t.Fatalf("by name: got %q, want %q", got, iface.Name)
	}
	if got := zoneInterfaceName(strconv.Itoa(iface.Index)); got != iface.Name {
		t.Fatalf("by index %d: got %q, want %q", iface.Index, got, iface.Name)
	}
}

// Before the zone was split off, ParseIP failed on every zoned endpoint and the
// donor printed "interface metadata unavailable" for a working cabled link.
func TestEndpointConnectionLabelsZonedLinkLocalEndpoint(t *testing.T) {
	ifaces, err := net.Interfaces()
	if err != nil || len(ifaces) == 0 {
		t.Skip("no network interfaces visible")
	}
	name := ifaces[0].Name
	for _, zone := range []string{name, strconv.Itoa(ifaces[0].Index)} {
		got := EndpointConnection("[fe80::1%" + zone + "]:9443")
		want := zonedLabel(net.ParseIP("fe80::1"), name, hardwarePorts())
		if got != want {
			t.Fatalf("zone %q: got %q, want %q", zone, got, want)
		}
	}
	if got := EndpointConnection("[fe80::1%nexal-no-such-if0]:9443"); got != "Unknown connection type (interface metadata unavailable)" {
		t.Fatalf("unknown zone: got %q", got)
	}
}
