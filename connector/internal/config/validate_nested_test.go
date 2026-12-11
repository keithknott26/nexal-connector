package config

import (
	"strings"
	"testing"
	"time"
)

// Config.Validate must surface errors from its nested sections, not just its
// own top-level fields: a bad discovery gate or guest grant has to refuse the
// whole config rather than load with that section silently ignored.
func TestConfigValidatePropagatesNestedSectionErrors(t *testing.T) {
	fp := strings.Repeat("a", 64)
	now := time.Now().UTC()
	cases := map[string]struct {
		mutate func(*Config)
		want   string
	}{
		"discovery without fingerprint": {
			func(c *Config) { c.Discovery = &Discovery{LANDiscovery: true, PeerPort: 7000} },
			"deviceFingerprint",
		},
		"discovery without port": {
			func(c *Config) { c.Discovery = &Discovery{WANRendezvous: true, DeviceFingerprint: fp} },
			"peerPort",
		},
		"disabled discovery with malformed fingerprint": {
			func(c *Config) { c.Discovery = &Discovery{DeviceFingerprint: strings.ToUpper(fp)} },
			"64 lowercase hex",
		},
		"guest grant longer than an hour": {
			func(c *Config) {
				c.GuestAccess = &GuestAccess{GrantID: "grant_1", ReceivedAt: now.Format(time.RFC3339Nano),
					AccessExpiresAt: now.Add(2 * time.Hour).Format(time.RFC3339Nano), InviterEmail: "owner@example.com"}
			},
			"temporary access deadline",
		},
		"guest grant with bad contact": {
			func(c *Config) {
				c.GuestAccess = &GuestAccess{GrantID: "grant_1", ReceivedAt: now.Format(time.RFC3339Nano),
					AccessExpiresAt: now.Add(time.Hour).Format(time.RFC3339Nano), InviterEmail: "Owner <owner@example.com>"}
			},
			"invitation contact",
		},
	}
	for name, tc := range cases {
		c := validBaseConfig()
		tc.mutate(&c)
		err := c.Validate()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Validate() = %v, want error containing %q", name, err, tc.want)
		}
	}

	c := validBaseConfig()
	c.Discovery = &Discovery{LANDiscovery: true, DeviceFingerprint: fp, PeerPort: 7000}
	c.GuestAccess = &GuestAccess{GrantID: "grant_1", ReceivedAt: now.Format(time.RFC3339Nano),
		AccessExpiresAt: now.Add(time.Hour).Format(time.RFC3339Nano), InviterEmail: "owner@example.com"}
	if err := c.Validate(); err != nil {
		t.Errorf("fully configured discovery and guest grant rejected: %v", err)
	}
}

// A coordinator URL whose authority is only a port has a non-empty Host but no
// hostname; it must be refused rather than dialled as the local machine.
func TestValidateURLRejectsPortOnlyAuthority(t *testing.T) {
	err := ValidateURL("https://:443", false)
	if err == nil || !strings.Contains(err.Error(), "hostname") {
		t.Fatalf("ValidateURL(https://:443) = %v, want missing-hostname error", err)
	}
}
