package timemachine

import "testing"

// A canonical prefix whose first address is private can still reach past the
// private block; every such prefix would land in smb.conf's "hosts allow".
func TestValidateRefusesMeshCIDRThatSpillsIntoPublicSpace(t *testing.T) {
	for _, cidr := range []string{
		"10.0.0.0/7",     // also 11.0.0.0/8
		"192.168.0.0/15", // also 192.169.0.0/16
		"fc00::/6",       // also fe00::/7, link-local and multicast
	} {
		c := validConfig()
		c.MeshCIDRs = []string{cidr}
		if err := c.Validate(); err == nil {
			t.Errorf("mesh CIDR %s was accepted", cidr)
		}
	}
}

func TestValidateAcceptsMeshCIDRsInsidePrivateRanges(t *testing.T) {
	for _, cidr := range []string{
		"10.0.0.0/8", "10.20.0.0/16", "172.16.0.0/12", "172.31.255.0/24",
		"192.168.0.0/16", "192.168.1.0/24", "100.64.0.0/10", "100.127.0.0/16",
		"fc00::/7", "fd12:3456::/32", "10.1.2.3/32",
	} {
		c := validConfig()
		c.MeshCIDRs = []string{cidr}
		if err := c.Validate(); err != nil {
			t.Errorf("mesh CIDR %s was refused: %v", cidr, err)
		}
	}
}
