package lab

import (
	"encoding/json"
	"errors"
	"net"
	"reflect"
	"testing"
)

func TestAddressesKeepsUniquePrivateIPsInOrder(t *testing.T) {
	cidr := func(s string) net.Addr {
		ip, n, err := net.ParseCIDR(s)
		if err != nil {
			t.Fatal(err)
		}
		n.IP = ip
		return n
	}
	list := func() ([]net.Addr, error) {
		return []net.Addr{
			cidr("127.0.0.1/8"),                      // loopback: not private
			cidr("192.168.1.20/24"),                  // private
			cidr("8.8.8.8/32"),                       // public
			cidr("10.0.0.5/8"),                       // private
			cidr("192.168.1.20/24"),                  // duplicate on a second interface
			cidr("fd00::1/64"),                       // IPv6 ULA: private
			cidr("fe80::1/64"),                       // link-local: not IsPrivate
			&net.IPAddr{IP: net.ParseIP("10.1.1.1")}, // no prefix: ParseCIDR fails, skipped
		}, nil
	}
	got, err := addresses(list)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"192.168.1.20", "10.0.0.5", "fd00::1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("addresses = %v, want %v", got, want)
	}
}

func TestAddressesPropagatesListError(t *testing.T) {
	boom := errors.New("boom")
	got, err := addresses(func() ([]net.Addr, error) { return nil, boom })
	if !errors.Is(err, boom) || got != nil {
		t.Fatalf("addresses = %v, %v; want nil, boom", got, err)
	}
}

func TestAddressesEncodesEmptyArrayWhenNoPrivateIP(t *testing.T) {
	got, err := addresses(func() ([]net.Addr, error) {
		return []net.Addr{&net.IPNet{IP: net.ParseIP("127.0.0.1"), Mask: net.CIDRMask(8, 32)}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(got)
	if err != nil || string(raw) != "[]" {
		t.Fatalf("addresses JSON = %s, %v; want []", raw, err)
	}
}
