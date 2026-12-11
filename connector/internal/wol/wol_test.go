package wol

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
)

func TestParseMAC(t *testing.T) {
	good := map[string]string{
		"aa:bb:cc:dd:ee:ff": "aa:bb:cc:dd:ee:ff", // 0xaa: group bit clear, so unicast
		"3C-22-FB-01-02-03": "3c:22:fb:01:02:03",
		"3c:22:fb:01:02:03": "3c:22:fb:01:02:03",
		"02:00:00:00:00:01": "02:00:00:00:00:01", // locally administered is a valid wake target
	}
	for in, want := range good {
		mac, err := ParseMAC(in)
		if err != nil || mac.String() != want {
			t.Errorf("ParseMAC(%q) = %v, %v; want %s", in, mac, err, want)
		}
	}
	bad := []string{
		"", "aa:bb:cc:dd:ee", "aa:bb:cc:dd:ee:ff:00", "aa:bb-cc:dd:ee:ff", "aa.bb.cc.dd.ee.ff",
		"aabb.ccdd.eeff", "gg:bb:cc:dd:ee:ff", "aa:bb:cc:dd:ee:f ", " aa:bb:cc:dd:ee:f",
		"00:00:00:00:00:00", // zero
		"ff:ff:ff:ff:ff:ff", // broadcast
		"01:00:5e:00:00:01", // IPv4 multicast
		"33:33:00:00:00:01", // IPv6 multicast
		"aa:bb:cc:dd:ee:ff\n",
	}
	for _, in := range bad {
		if _, err := ParseMAC(in); err == nil {
			t.Errorf("ParseMAC(%q) accepted", in)
		}
	}
}

func TestBuildMagicPacket(t *testing.T) {
	mac, _ := ParseMAC("3c:22:fb:01:02:03")
	p, err := BuildMagicPacket(mac)
	if err != nil {
		t.Fatal(err)
	}
	if len(p) != 102 {
		t.Fatalf("len = %d, want 102", len(p))
	}
	if !bytes.Equal(p[:6], []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}) {
		t.Fatal("sync stream is not six 0xFF bytes")
	}
	for i := 0; i < 16; i++ {
		if !bytes.Equal(p[6+i*6:12+i*6], mac) {
			t.Fatalf("repetition %d is wrong", i)
		}
	}
	if _, err := BuildMagicPacket(net.HardwareAddr{1, 2, 3, 4, 5, 6}); err == nil {
		t.Fatal("multicast MAC accepted by BuildMagicPacket")
	}
	if _, err := BuildMagicPacket(net.HardwareAddr{2, 3, 4, 5, 6, 7, 8, 9}); err == nil {
		t.Fatal("EUI-64 accepted by BuildMagicPacket")
	}
}

func TestDirectedBroadcasts(t *testing.T) {
	up := net.FlagUp | net.FlagBroadcast
	in := []ifaceV4{
		{Name: "en0", Flags: up, Prefix: netip.MustParsePrefix("192.168.1.23/24")},
		{Name: "en1", Flags: up, Prefix: netip.MustParsePrefix("10.20.5.9/22")},
		{Name: "en7", Flags: up, Prefix: netip.MustParsePrefix("192.168.1.99/24")},              // same LAN: deduplicated
		{Name: "en2", Flags: net.FlagBroadcast, Prefix: netip.MustParsePrefix("172.16.0.2/16")}, // down
		{Name: "lo0", Flags: up | net.FlagLoopback, Prefix: netip.MustParsePrefix("127.0.0.1/8")},
		{Name: "utun3", Flags: up, Prefix: netip.MustParsePrefix("100.64.0.2/10")},
		{Name: "bridge0", Flags: up, Prefix: netip.MustParsePrefix("192.168.2.1/24")},
		{Name: "en3", Flags: up, Prefix: netip.MustParsePrefix("169.254.10.1/16")},      // link-local
		{Name: "en4", Flags: up, Prefix: netip.MustParsePrefix("192.0.2.1/31")},         // no broadcast
		{Name: "en5", Flags: net.FlagUp, Prefix: netip.MustParsePrefix("192.0.2.9/24")}, // not broadcast-capable
	}
	// Driven through SendDetailed, the only production path that picks
	// broadcast destinations, with per-interface binding off so every packet
	// goes through the shared fake socket.
	udp := &fakeUDP{}
	withFakes(t, in, nil, udp)
	mac, _ := ParseMAC("3c:22:fb:01:02:03")
	rep, err := SendDetailed([]net.HardwareAddr{mac})
	if err != nil {
		t.Fatalf("SendDetailed: %v", err)
	}
	var got []netip.Addr
	for _, a := range rep.Attempts {
		if !a.Limited {
			got = append(got, netip.MustParseAddr(a.Destination))
		}
	}
	if len(rep.Skipped) != len(in)-len(got) {
		t.Fatalf("skipped %d interfaces, want %d: %+v", len(rep.Skipped), len(in)-len(got), rep.Skipped)
	}
	want := []netip.Addr{netip.MustParseAddr("192.168.1.255"), netip.MustParseAddr("10.20.7.255")}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

type fakeUDP struct {
	sent    []netip.AddrPort
	fail    map[netip.Addr]bool
	packets [][]byte
}

func (f *fakeUDP) WriteToUDPAddrPort(b []byte, a netip.AddrPort) (int, error) {
	if f.fail[a.Addr()] {
		return 0, errors.New("unreachable")
	}
	f.sent = append(f.sent, a)
	f.packets = append(f.packets, append([]byte(nil), b...))
	return len(b), nil
}
func (f *fakeUDP) Close() error { return nil }

func withFakes(t *testing.T, ifaces []ifaceV4, raw []net.Interface, udp *fakeUDP) {
	t.Helper()
	oldIf, oldUDP, oldBind, oldPorts := systemInterfaces, openUDP, bindPerInterface, systemHardwarePorts
	bindPerInterface = false
	systemHardwarePorts = func(context.Context) []string { return nil }
	systemInterfaces = func() ([]ifaceV4, []net.Interface, error) { return ifaces, raw, nil }
	openUDP = func() (udpSender, error) { return udp, nil }
	t.Cleanup(func() {
		systemInterfaces, openUDP, bindPerInterface, systemHardwarePorts = oldIf, oldUDP, oldBind, oldPorts
	})
}

func TestSend(t *testing.T) {
	up := net.FlagUp | net.FlagBroadcast
	udp := &fakeUDP{}
	withFakes(t, []ifaceV4{
		{Name: "en0", Flags: up, Prefix: netip.MustParsePrefix("192.168.1.23/24")},
		{Name: "en1", Flags: up, Prefix: netip.MustParsePrefix("10.0.0.5/8")},
	}, nil, udp)
	a, _ := ParseMAC("3c:22:fb:01:02:03")
	b, _ := ParseMAC("3c:22:fb:01:02:04")
	n, err := Send([]net.HardwareAddr{a, b})
	if err != nil || n != 2 {
		t.Fatalf("Send = %d, %v; want 2 interfaces", n, err)
	}
	// 2 MACs x (2 directed + 1 limited).
	if len(udp.sent) != 6 {
		t.Fatalf("sent %d packets, want 6: %v", len(udp.sent), udp.sent)
	}
	for _, d := range udp.sent {
		if d.Port() != 9 {
			t.Fatalf("sent to port %d, want 9", d.Port())
		}
	}
	if udp.sent[len(udp.sent)-1].Addr() != netip.MustParseAddr("255.255.255.255") {
		t.Fatal("limited broadcast not sent")
	}
	if _, err := Send(nil); err == nil {
		t.Fatal("empty MAC list accepted")
	}
	many := make([]net.HardwareAddr, MaxMACs+1)
	for i := range many {
		many[i] = a
	}
	if _, err := Send(many); err == nil {
		t.Fatal("over-cap MAC list accepted")
	}
}

func TestSendAllFail(t *testing.T) {
	udp := &fakeUDP{fail: map[netip.Addr]bool{netip.MustParseAddr("255.255.255.255"): true}}
	withFakes(t, nil, nil, udp)
	a, _ := ParseMAC("3c:22:fb:01:02:03")
	if _, err := Send([]net.HardwareAddr{a}); err == nil {
		t.Fatal("Send reported success with nothing sent")
	}
}

func TestSendDetailedSetupFailures(t *testing.T) {
	a, _ := ParseMAC("3c:22:fb:01:02:03")
	macs := []net.HardwareAddr{a}

	t.Run("interface enumeration fails", func(t *testing.T) {
		withFakes(t, nil, nil, &fakeUDP{})
		systemInterfaces = func() ([]ifaceV4, []net.Interface, error) { return nil, nil, errors.New("boom") }
		var traced []Report
		SetTrace(func(r Report) { traced = append(traced, r) })
		t.Cleanup(func() { SetTrace(nil) })
		rep, err := SendDetailed(macs)
		if err == nil || err.Error() != "cannot enumerate network interfaces" {
			t.Fatalf("err = %v", err)
		}
		if len(rep.MACs) != 1 || len(traced) != 1 {
			t.Fatalf("report MACs %v, traced %d; want 1 masked MAC and 1 trace", rep.MACs, len(traced))
		}
	})

	t.Run("udp socket cannot open", func(t *testing.T) {
		withFakes(t, nil, nil, &fakeUDP{})
		openUDP = func() (udpSender, error) { return nil, errors.New("no socket") }
		if _, err := SendDetailed(macs); err == nil || err.Error() != "cannot open a UDP socket for Wake-on-LAN" {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("invalid MAC is rejected before any I/O", func(t *testing.T) {
		udp := &fakeUDP{}
		withFakes(t, nil, nil, udp)
		if _, err := SendDetailed([]net.HardwareAddr{{1, 2, 3}}); err == nil {
			t.Fatal("short MAC accepted")
		}
		if len(udp.sent) != 0 {
			t.Fatalf("sent %d packets for an invalid MAC", len(udp.sent))
		}
	})
}

func TestCollectLocal(t *testing.T) {
	up := net.FlagUp | net.FlagBroadcast
	raw := []net.Interface{
		{Name: "lo0", Flags: net.FlagUp | net.FlagLoopback},
		{Name: "en0", Flags: up, HardwareAddr: net.HardwareAddr{0x3c, 0x22, 0xfb, 1, 2, 3}},
		{Name: "en1", Flags: up, HardwareAddr: net.HardwareAddr{0x3c, 0x22, 0xfb, 1, 2, 4}},
		{Name: "en9", Flags: net.FlagBroadcast, HardwareAddr: net.HardwareAddr{0x3c, 0x22, 0xfb, 1, 2, 5}}, // down: MAC kept
		{Name: "en2", Flags: up, HardwareAddr: net.HardwareAddr{0x3e, 0x22, 0xfb, 1, 2, 6}},                // locally administered
		{Name: "awdl0", Flags: up, HardwareAddr: net.HardwareAddr{0x3c, 0x22, 0xfb, 9, 9, 9}},
		{Name: "bridge0", Flags: up, HardwareAddr: net.HardwareAddr{0x3c, 0x22, 0xfb, 8, 8, 8}},
		{Name: "en3", Flags: up, HardwareAddr: net.HardwareAddr{0, 0, 0, 0, 0, 0}},
		{Name: "utun0", Flags: up},
	}
	v4 := []ifaceV4{
		{Name: "en0", Flags: up, Prefix: netip.MustParsePrefix("192.168.1.23/24")},
		{Name: "en1", Flags: up, Prefix: netip.MustParsePrefix("10.0.4.5/22")},
		{Name: "en2", Flags: up, Prefix: netip.MustParsePrefix("172.20.0.5/16")}, // private Wi-Fi MAC in use on this LAN: a wake target
		{Name: "bridge0", Flags: up, Prefix: netip.MustParsePrefix("192.168.2.1/24")},
		{Name: "en0", Flags: up, Prefix: netip.MustParsePrefix("169.254.3.3/16")}, // link-local
	}
	withFakes(t, v4, raw, &fakeUDP{})
	f := CollectLocal(context.Background())
	wantMACs := []string{"3c:22:fb:01:02:03", "3c:22:fb:01:02:04", "3c:22:fb:01:02:05", "3e:22:fb:01:02:06"}
	if len(f.MACs) != len(wantMACs) {
		t.Fatalf("MACs = %v, want %v", f.MACs, wantMACs)
	}
	for i := range wantMACs {
		if f.MACs[i] != wantMACs[i] {
			t.Fatalf("MACs = %v, want %v", f.MACs, wantMACs)
		}
	}
	if len(f.Prefixes) != 3 || f.Prefixes[0] != "10.0.4.0/22" || f.Prefixes[1] != "172.20.0.0/16" || f.Prefixes[2] != "192.168.1.0/24" {
		t.Fatalf("Prefixes = %v", f.Prefixes)
	}
	if f.LANKey != LANKey([]string{"192.168.1.0/24", "10.0.4.0/22", "172.20.0.0/16"}) || len(f.LANKey) != 64 {
		t.Fatalf("LANKey = %q", f.LANKey)
	}
	if f.WakeForNetwork == "" {
		t.Fatal("wake-for-network must be enabled, disabled or unknown, never empty")
	}
}

func TestLANKey(t *testing.T) {
	a := LANKey([]string{"192.168.1.0/24", "10.0.0.0/8"})
	if a != LANKey([]string{"10.0.0.0/8", "192.168.1.0/24"}) || len(a) != 64 {
		t.Fatal("LANKey depends on enumeration order")
	}
	if a != LANKey([]string{"10.0.0.0/8", "192.168.1.0/24", "10.0.0.0/8"}) {
		t.Fatal("LANKey depends on duplicates")
	}
	// Exact definition: sha256 hex of the sorted prefixes joined by ",", with no
	// public address mixed in (the coordinator salts it with the source IP).
	sum := sha256.Sum256([]byte("10.0.0.0/8,192.168.1.0/24"))
	if a != hex.EncodeToString(sum[:]) {
		t.Fatalf("LANKey = %s, want sha256 of the joined prefixes", a)
	}
	if LANKey([]string{"192.168.1.0/24"}) == LANKey([]string{"192.168.2.0/24"}) {
		t.Fatal("different LANs share a key")
	}
	if LANKey(nil) != "" {
		t.Fatal("no prefixes must yield no key")
	}
}

func TestParseWomp(t *testing.T) {
	const sample = `System-wide power settings:
Currently in use:
 standby              0
 Sleep On Power Button 1
 womp                 1
 autorestart          0
 hibernatefile        /var/vm/sleepimage
`
	if ParseWomp([]byte(sample)) != WakeEnabled {
		t.Fatal("womp 1 not read as enabled")
	}
	if ParseWomp([]byte(" womp                 0\n")) != WakeDisabled {
		t.Fatal("womp 0 not read as disabled")
	}
	for _, s := range []string{"", " standby 0\n", " womp 1\n womp 0\n", " womp 2\n", " wompx 1\n", "womp 1 extra\n"} {
		if ParseWomp([]byte(s)) != WakeUnknown {
			t.Errorf("ParseWomp(%q) was not unknown", s)
		}
	}
}

func TestPrefixKeysShareAnyPrefix(t *testing.T) {
	home := PrefixKeys([]string{"192.168.1.0/24"})
	multi := PrefixKeys([]string{"10.0.4.0/22", "192.168.1.0/24", "192.168.1.0/24"})
	if len(home) != 1 || len(multi) != 2 {
		t.Fatalf("PrefixKeys sizes = %d, %d", len(home), len(multi))
	}
	shared := false
	for _, k := range multi {
		if k == home[0] {
			shared = true
		}
		if len(k) != 64 {
			t.Fatalf("key %q is not a hex sha256", k)
		}
	}
	if !shared {
		t.Fatal("a Mac with an extra prefix must still share the home prefix key")
	}
	if PrefixKeys(nil) == nil || len(PrefixKeys(nil)) != 0 {
		t.Fatal("PrefixKeys(nil) must be an empty, non-nil slice")
	}
	if home[0] == LANKey([]string{"192.168.1.0/24"}) {
		t.Fatal("prefix keys must be domain-separated from LANKey")
	}
}

func TestParseHardwarePorts(t *testing.T) {
	out := []byte("\nHardware Port: Ethernet\nDevice: en0\nEthernet Address: 3C:22:FB:0A:0B:0C\n\nHardware Port: Wi-Fi\nDevice: en1\nEthernet Address: 3c:22:fb:0a:0b:0d\n\nHardware Port: Thunderbolt Bridge\nDevice: bridge0\nEthernet Address: 36:00:00:00:00:01\n\nVLAN Configurations\n===================\n")
	got := ParseHardwarePorts(out)
	if len(got) != 2 || got[0] != "3c:22:fb:0a:0b:0c" || got[1] != "3c:22:fb:0a:0b:0d" {
		t.Fatalf("got %v", got)
	}
}

func TestPlaceholderMACIsNotWakeable(t *testing.T) {
	if err := checkUnicast(net.HardwareAddr{0x02, 0, 0, 0, 0, 0}); err == nil {
		t.Fatal("02:00:00:00:00:00 names no hardware and must be rejected")
	}
	if err := checkUnicast(net.HardwareAddr{0x02, 0, 0, 0, 0, 1}); err != nil {
		t.Fatalf("a real locally administered address must stay valid: %v", err)
	}
}

func TestCheckUnicastRejectsEachInvalidShape(t *testing.T) {
	cases := []struct {
		name string
		mac  net.HardwareAddr
		want string
	}{
		{"nil", nil, "six octets"},
		{"too short", net.HardwareAddr{0x3c, 0x22, 0xfb, 0x0a, 0x0b}, "six octets"},
		{"too long", net.HardwareAddr{0x3c, 0x22, 0xfb, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e}, "six octets"},
		{"broadcast", net.HardwareAddr{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, "multicast"},
		{"multicast", net.HardwareAddr{0x01, 0x00, 0x5e, 0x00, 0x00, 0x01}, "multicast"},
		{"all zero", net.HardwareAddr{0, 0, 0, 0, 0, 0}, "all-zero"},
	}
	for _, c := range cases {
		err := checkUnicast(c.mac)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want error containing %q", c.name, err, c.want)
		}
	}
	if err := checkUnicast(net.HardwareAddr{0x3c, 0x22, 0xfb, 0x0a, 0x0b, 0x0c}); err != nil {
		t.Errorf("ordinary unicast MAC rejected: %v", err)
	}
}

func TestSkipReason(t *testing.T) {
	const up = net.FlagUp | net.FlagBroadcast
	cases := []struct {
		name string
		in   ifaceV4
		want string
	}{
		{"usable", ifaceV4{"en0", up, netip.MustParsePrefix("192.168.1.5/24")}, ""},
		{"down", ifaceV4{"en0", net.FlagBroadcast, netip.MustParsePrefix("192.168.1.5/24")}, "interface down"},
		{"no broadcast", ifaceV4{"en0", net.FlagUp, netip.MustParsePrefix("192.168.1.5/24")}, "not broadcast-capable"},
		{"loopback flag", ifaceV4{"en0", up | net.FlagLoopback, netip.MustParsePrefix("192.168.1.5/24")}, "loopback"},
		{"point-to-point", ifaceV4{"en0", up | net.FlagPointToPoint, netip.MustParsePrefix("192.168.1.5/24")}, "point-to-point"},
		{"virtual", ifaceV4{"utun3", up, netip.MustParsePrefix("192.168.1.5/24")}, "virtual interface (tunnel, bridge or similar)"},
		{"ipv6", ifaceV4{"en0", up, netip.MustParsePrefix("fe80::1/64")}, "not IPv4"},
		{"loopback addr", ifaceV4{"en0", up, netip.MustParsePrefix("127.0.0.2/8")}, "loopback address"},
		{"link-local", ifaceV4{"en0", up, netip.MustParsePrefix("169.254.1.1/16")}, "link-local address"},
		{"/31", ifaceV4{"en0", up, netip.MustParsePrefix("10.0.0.1/31")}, "/31 has no broadcast address"},
		{"/30 ok", ifaceV4{"en0", up, netip.MustParsePrefix("10.0.0.1/30")}, ""},
	}
	for _, c := range cases {
		if got := skipReason(c.in); got != c.want {
			t.Errorf("%s: skipReason = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestHexNibbleBoundaries(t *testing.T) {
	valid := map[byte]byte{'0': 0, '9': 9, 'a': 10, 'f': 15, 'A': 10, 'F': 15}
	for c, want := range valid {
		if got, ok := hexNibble(c); !ok || got != want {
			t.Errorf("hexNibble(%q) = %d, %v; want %d, true", c, got, ok, want)
		}
	}
	// Bytes just outside each accepted range, plus separators and whitespace.
	for _, c := range []byte{'/', ':', '@', 'G', '`', 'g', ' ', '-', 0, 0xff} {
		if got, ok := hexNibble(c); ok || got != 0 {
			t.Errorf("hexNibble(%q) = %d, %v; want 0, false", c, got, ok)
		}
	}
}

func TestSendDetailedBoundPerInterface(t *testing.T) {
	up := net.FlagUp | net.FlagBroadcast
	shared := &fakeUDP{}
	withFakes(t, []ifaceV4{
		{Name: "en0", Flags: up, Prefix: netip.MustParsePrefix("192.168.1.23/24")},
		{Name: "en1", Flags: up, Prefix: netip.MustParsePrefix("192.168.1.99/24")}, // same broadcast as en0
		{Name: "utun3", Flags: up, Prefix: netip.MustParsePrefix("10.8.0.2/24")},
	}, nil, shared)
	bindPerInterface = true
	own := map[netip.Addr]*fakeUDP{}
	oldFrom := openUDPFrom
	t.Cleanup(func() { openUDPFrom = oldFrom })
	openUDPFrom = func(ip netip.Addr) (udpSender, error) {
		u := &fakeUDP{}
		own[ip] = u
		return u, nil
	}
	a, _ := ParseMAC("3c:22:fb:01:02:03")
	rep, err := SendDetailed([]net.HardwareAddr{a})
	if err != nil {
		t.Fatal(err)
	}
	if len(own) != 1 {
		t.Fatalf("opened %d bound sockets, want 1 (duplicate and virtual interfaces skipped)", len(own))
	}
	if len(shared.sent) != 0 {
		t.Fatalf("shared socket used %d times despite a bound interface", len(shared.sent))
	}
	if len(rep.Attempts) != 2 || !rep.Attempts[0].Bound || !rep.Attempts[1].Limited {
		t.Fatalf("attempts = %+v, want a bound directed attempt then a bound limited one", rep.Attempts)
	}
	if len(rep.Skipped) != 2 {
		t.Fatalf("skipped = %+v, want the duplicate and the virtual interface", rep.Skipped)
	}
}

// Output larger than the 256 KiB guard is refused rather than parsed, so a
// runaway or hostile pmset/networksetup cannot be mined for a plausible line.
func TestParsersRejectOversizeOutput(t *testing.T) {
	pad := bytes.Repeat([]byte("x\n"), 140<<10) // 280 KiB of filler
	womp := append([]byte(" womp 1\n"), pad...)
	if got := ParseWomp(womp); got != WakeUnknown {
		t.Fatalf("oversize pmset output read as %q, want unknown", got)
	}
	hw := append([]byte("Ethernet Address: 3C:22:FB:0A:0B:0C\n"), pad...)
	if got := ParseHardwarePorts(hw); got != nil {
		t.Fatalf("oversize networksetup output yielded %v, want nil", got)
	}
}

func TestSendDetailedSendsARepeatedMACOnce(t *testing.T) {
	udp := &fakeUDP{}
	withFakes(t, []ifaceV4{{Name: "en0", Flags: net.FlagUp | net.FlagBroadcast,
		Prefix: netip.MustParsePrefix("192.168.1.23/24")}}, nil, udp)
	a, _ := ParseMAC("3c:22:fb:01:02:03")
	same, _ := ParseMAC("3C-22-FB-01-02-03")
	b, _ := ParseMAC("3c:22:fb:01:02:04")
	rep, err := SendDetailed([]net.HardwareAddr{a, same, b, a})
	if err != nil {
		t.Fatalf("SendDetailed: %v", err)
	}
	if len(rep.MACs) != 2 || rep.MACs[0] != MaskMAC(a) || rep.MACs[1] != MaskMAC(b) {
		t.Fatalf("report MACs = %v; want the two distinct addresses in order", rep.MACs)
	}
	// 2 distinct MACs x (1 directed + 1 limited).
	if len(udp.sent) != 4 {
		t.Fatalf("sent %d packets, want 4: %v", len(udp.sent), udp.sent)
	}
	for _, at := range rep.Attempts {
		if at.Packets != 2 {
			t.Fatalf("attempt %+v sent %d packets; want 2", at, at.Packets)
		}
	}
}
