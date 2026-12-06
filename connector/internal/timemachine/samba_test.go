package timemachine

import (
	"strings"
	"testing"
)

func TestRenderSambaShareHardensAndInterpolatesConfig(t *testing.T) {
	out, err := RenderSambaShare(validConfig())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"[NexalBackup]\n",
		"path = /mnt/nexal-backup\n",
		"guest ok = no\n",
		"hosts allow = 100.64.0.0/10 10.20.0.0/16\n",
		"hosts deny = 0.0.0.0/0 ::/0\n",
		"smb encrypt = required\n",
		"server signing = mandatory\n",
		"fruit:time machine = yes\n",
		"fruit:time machine max size = 536870912000\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("share stanza missing %q:\n%s", want, out)
		}
	}
}

func TestRenderSambaShareRefusesDisabledAndInvalidConfig(t *testing.T) {
	if _, err := RenderSambaShare(Config{}); err == nil {
		t.Fatal("disabled config must not render a share")
	}
	c := validConfig()
	c.MeshCIDRs = nil
	if _, err := RenderSambaShare(c); err == nil {
		t.Fatal("config without mesh CIDRs must not render a share")
	}
}

// A mount path is written verbatim into the share stanza, so one carrying a
// line break or smb.conf structure would add directives or a whole section.
func TestRenderSambaShareRefusesMountPathThatEscapesItsLine(t *testing.T) {
	for name, path := range map[string]string{
		"newline section": "/mnt/x\n[open]\n    path = /\n    guest ok = yes",
		"carriage return": "/mnt/x\r    guest ok = yes",
		"nul":             "/mnt/x\x00y",
		"tab":             "/mnt/x\ty",
		"delete":          "/mnt/x\x7fy",
		"continuation":    "/mnt/x\\",
		"comment":         "/mnt/x;y",
		"hash comment":    "/mnt/x#y",
		"section":         "/mnt/[x]",
		"assignment":      "/mnt/x=y",
		"trailing space":  "/mnt/x ",
	} {
		t.Run(name, func(t *testing.T) {
			c := validConfig()
			c.MountPath = path
			if err := c.Validate(); err == nil {
				t.Fatalf("mount path %q must be rejected", path)
			}
			if out, err := RenderSambaShare(c); err == nil || out != "" {
				t.Fatalf("mount path %q rendered a stanza:\n%s", path, out)
			}
			if s := Evaluate(c, Observation{Platform: "linux"}); s.State != "blocked" || s.DetailCode != "invalid_coordinator_config" {
				t.Fatalf("status = %+v, want blocked/invalid_coordinator_config", s)
			}
		})
	}
	// Ordinary paths, including spaces and non-ASCII names, stay valid.
	for _, path := range []string{"/var/lib/nexal/time-machine/net_1-A", "/mnt/My Backups/tm", "/mnt/sauvegardé"} {
		c := validConfig()
		c.MountPath = path
		if err := c.Validate(); err != nil {
			t.Fatalf("mount path %q rejected: %v", path, err)
		}
	}
}
