package tunnel

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"nexal/connector/internal/config"
)

// TestValidateRejectsEachPinDefect proves every individual defect in the pin
// is refused with its own reason, so one check cannot silently shadow another.
func TestValidateRejectsEachPinDefect(t *testing.T) {
	const listen = "127.0.0.1:8788"
	arch := "amd64"
	if runtime.GOARCH == "amd64" {
		arch = "arm64"
	}
	cases := []struct {
		name   string
		mutate func(t *testing.T, p *config.Tunnel)
		want   string
	}{
		{"relative token path", func(_ *testing.T, p *config.Tunnel) { p.TokenFile = "tunnel.token" }, "must be absolute"},
		{"short digest", func(_ *testing.T, p *config.Tunnel) { p.SHA256 = "abcd" }, "SHA256 required"},
		{"non-hex digest", func(_ *testing.T, p *config.Tunnel) { p.SHA256 = strings.Repeat("z", 64) }, "SHA256 required"},
		{"non-calendar version", func(_ *testing.T, p *config.Tunnel) { p.Version = "latest" }, "release version"},
		{"architecture mismatch", func(_ *testing.T, p *config.Tunnel) { p.Architecture = arch }, "architecture"},
		{"http source", func(_ *testing.T, p *config.Tunnel) { p.SourceURL = strings.Replace(p.SourceURL, "https", "http", 1) }, "source URL"},
		{"source for other version", func(_ *testing.T, p *config.Tunnel) {
			p.SourceURL = strings.Replace(p.SourceURL, "/2026.1.0/", "/2025.1.0/", 1)
		}, "source URL"},
		{"source with query", func(_ *testing.T, p *config.Tunnel) { p.SourceURL += "?x=1" }, "source URL"},
		{"blank verification method", func(_ *testing.T, p *config.Tunnel) { p.VerificationMethod = "  " }, "verification method"},
		{"oversized verification method", func(_ *testing.T, p *config.Tunnel) { p.VerificationMethod = strings.Repeat("v", 513) }, "verification method"},
		{"dotless hostname", func(_ *testing.T, p *config.Tunnel) { p.Hostname = "localhost" }, "hostname"},
		{"uppercase hostname", func(_ *testing.T, p *config.Tunnel) { p.Hostname = "Host.Example.test" }, "hostname"},
		{"double-dot hostname", func(_ *testing.T, p *config.Tunnel) { p.Hostname = "host..example.test" }, "hostname"},
		{"hyphen-led label", func(_ *testing.T, p *config.Tunnel) { p.Hostname = "host.-example.test" }, "hostname"},
		{"hyphen-ended label", func(_ *testing.T, p *config.Tunnel) { p.Hostname = "host-.example.test" }, "hostname"},
		{"oversized label", func(_ *testing.T, p *config.Tunnel) { p.Hostname = strings.Repeat("a", 64) + ".example.test" }, "hostname"},
		{"missing binary", func(_ *testing.T, p *config.Tunnel) { p.Binary = filepath.Join(filepath.Dir(p.Binary), "gone") }, "pinned binary must be regular"},
		{"world-writable binary", func(t *testing.T, p *config.Tunnel) {
			if err := os.Chmod(p.Binary, 0702); err != nil {
				t.Fatal(err)
			}
		}, "pinned binary must be regular"},
		{"non-executable binary", func(t *testing.T, p *config.Tunnel) {
			if err := os.Chmod(p.Binary, 0600); err != nil {
				t.Fatal(err)
			}
		}, "pinned binary must be regular"},
		{"short token", func(t *testing.T, p *config.Tunnel) {
			if err := os.WriteFile(p.TokenFile, []byte("short"), 0600); err != nil {
				t.Fatal(err)
			}
		}, "invalid cloudflared token"},
		{"token with inner whitespace", func(t *testing.T, p *config.Tunnel) {
			if err := os.WriteFile(p.TokenFile, []byte(strings.Repeat("t", 20)+" "+strings.Repeat("t", 20)), 0600); err != nil {
				t.Fatal(err)
			}
		}, "invalid cloudflared token"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := fixture(t)
			c.mutate(t, &p)
			err := Validate(p, listen)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want error containing %q", err, c.want)
			}
		})
	}
	if err := Validate(fixture(t), listen); err != nil {
		t.Fatalf("unmutated fixture rejected: %v", err)
	}
}

// TestValidHostnameAcceptsOrdinaryNames guards the label rules against
// over-rejecting: interior hyphens, digits and a full 63-character label are
// all legitimate tunnel hostnames.
func TestValidHostnameAcceptsOrdinaryNames(t *testing.T) {
	for _, h := range []string{"host.example.test", "my-mac.example.test", "a.b", "1.example.test",
		"xn--bcher-kva.example.test", strings.Repeat("a", 63) + ".example.test"} {
		if !validHostname(h) {
			t.Errorf("%q rejected", h)
		}
	}
}

// TestValidateRefusesUnsafeListenLinkAndSourceShapes pins the remaining
// refusals: a non-loopback local API listen address, a binary reached through
// a symlink (Lstat must see the link itself, not its regular target), and
// source URLs that only look like the official release path.
func TestValidateRefusesUnsafeListenLinkAndSourceShapes(t *testing.T) {
	for _, listen := range []string{"0.0.0.0:8788", "localhost:8788", "127.0.0.1"} {
		if err := Validate(fixture(t), listen); err == nil {
			t.Errorf("listen %q accepted", listen)
		}
	}

	p := fixture(t)
	link := filepath.Join(t.TempDir(), "cloudflared")
	if err := os.Symlink(p.Binary, link); err != nil {
		t.Fatal(err)
	}
	p.Binary = link
	if err := Validate(p, "127.0.0.1:8788"); err == nil || !strings.Contains(err.Error(), "pinned binary must be regular") {
		t.Fatalf("symlinked binary: got %v", err)
	}

	for name, src := range map[string]string{
		"other host": "https://example.com/cloudflare/cloudflared/releases/download/2026.1.0/cloudflared-darwin-arm64.tgz",
		"userinfo":   "https://user@github.com/cloudflare/cloudflared/releases/download/2026.1.0/cloudflared-darwin-arm64.tgz",
		"fragment":   "https://github.com/cloudflare/cloudflared/releases/download/2026.1.0/cloudflared-darwin-arm64.tgz#x",
		"dot-dot":    "https://github.com/cloudflare/cloudflared/releases/download/2026.1.0/../evil.tgz",
		"escaped":    "https://github.com/cloudflare/cloudflared/releases/download/2026.1.0/a%2Fb.tgz",
	} {
		p := fixture(t)
		p.SourceURL = src
		if err := Validate(p, "127.0.0.1:8788"); err == nil || !strings.Contains(err.Error(), "source URL") {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

// TestValidateAcceptsUppercaseDigestAndTrailingNewlineToken pins the two
// tolerances Validate deliberately allows: the digest compares
// case-insensitively, and a token file's surrounding whitespace (the usual
// trailing newline from echo or an editor) is trimmed before the checks.
func TestValidateAcceptsUppercaseDigestAndTrailingNewlineToken(t *testing.T) {
	p := fixture(t)
	p.SHA256 = strings.ToUpper(p.SHA256)
	if err := os.WriteFile(p.TokenFile, []byte(strings.Repeat("t", 40)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Validate(p, "127.0.0.1:8788"); err != nil {
		t.Fatalf("uppercase digest with newline-terminated token rejected: %v", err)
	}
}
