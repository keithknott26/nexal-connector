package lab

import "testing"

// Every device prefix and port-name spelling connectionType recognises, so a
// reordered or trimmed case cannot silently relabel an interface in the menu.
func TestConnectionTypeCoversEveryRecognisedPrefixAndPortName(t *testing.T) {
	for _, tc := range []struct{ device, port, want string }{
		// Tunnel prefixes win even over a Wi-Fi or Ethernet port name.
		{"tun0", "", "VPN/tunnel (not verified LAN)"},
		{"ppp0", "Ethernet", "VPN/tunnel (not verified LAN)"},
		{"ipsec0", "Wi-Fi", "VPN/tunnel (not verified LAN)"},
		// Apple peer-to-peer links are not an ordinary Wi-Fi LAN.
		{"llw0", "Wi-Fi", "Apple peer-to-peer (not ordinary Wi-Fi LAN)"},
		// Port names are matched case-insensitively.
		{"en1", "WIFI", "Wi-Fi"},
		{"en2", "Wireless LAN", "Wi-Fi"},
		{"en3", "wlan", "Wi-Fi"},
		// Thunderbolt alone is not a bridge, and is not reported as wired.
		{"en5", "Thunderbolt 1", "Unknown connection type"},
		{"en8", "USB LAN", "Ethernet (wired)"},
		// A known port name takes precedence over a virtual device prefix.
		{"bridge1", "Ethernet", "Ethernet (wired)"},
		{"vmenet0", "", "Bridge/virtual (type unverified)"},
	} {
		if got := connectionType(tc.device, tc.port); got != tc.want {
			t.Errorf("connectionType(%q, %q) = %q, want %q", tc.device, tc.port, got, tc.want)
		}
	}
}
