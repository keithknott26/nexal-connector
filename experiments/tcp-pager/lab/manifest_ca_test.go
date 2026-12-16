package lab

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// LoadManifest is the receiver's admission check for a transferred bundle. These
// cases cover the guards TestManifestRejectsAlterations does not reach: the
// bundle directory itself, and a ca.pem whose fingerprint matches the manifest
// but which is not a usable CA. Each case asserts the specific refusal, so a
// later check cannot mask a regression in the one under test.
func TestLoadManifestRejectsUnsafeDirectory(t *testing.T) {
	t.Run("symlinked directory", func(t *testing.T) {
		state, _ := prepared(t)
		link := filepath.Join(t.TempDir(), "bundle")
		if err := os.Symlink(filepath.Join(state, "client"), link); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadManifest(link, true); err == nil || !strings.Contains(err.Error(), "bundle directory") {
			t.Fatalf("err = %v, want bundle directory refusal", err)
		}
	})
	t.Run("shared-writable directory", func(t *testing.T) {
		state, _ := prepared(t)
		dir := filepath.Join(state, "client")
		if err := os.Chmod(dir, 0777); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadManifest(dir, true); err == nil || !strings.Contains(err.Error(), "bundle directory") {
			t.Fatalf("err = %v, want bundle directory refusal", err)
		}
	})
	t.Run("missing directory", func(t *testing.T) {
		if _, err := LoadManifest(filepath.Join(t.TempDir(), "absent"), true); !os.IsNotExist(err) {
			t.Fatalf("err = %v, want not-exist", err)
		}
	})
}

// withCA replaces the bundle's ca.pem and re-pins the manifest to it, so only
// the CA content checks (not the fingerprint comparison) can refuse it.
func withCA(t *testing.T, dir string, m Manifest, ca []byte) {
	t.Helper()
	rewrite(t, filepath.Join(dir, "ca.pem"), ca)
	sum := sha256.Sum256(ca)
	m.CAFingerprint = hex.EncodeToString(sum[:])
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	rewrite(t, filepath.Join(dir, "connection.json"), b)
}

func TestLoadManifestRejectsUnusableCA(t *testing.T) {
	t.Run("missing ca.pem", func(t *testing.T) {
		state, _ := prepared(t)
		dir := filepath.Join(state, "client")
		if err := os.Remove(filepath.Join(dir, "ca.pem")); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadManifest(dir, true); !os.IsNotExist(err) {
			t.Fatalf("err = %v, want not-exist", err)
		}
	})
	for _, tc := range []struct {
		name string
		ca   func(dir string, ca []byte) []byte
		want string
	}{
		{"not PEM", func(string, []byte) []byte { return []byte("not a certificate\n") }, "invalid bundle CA"},
		{"trailing data after certificate", func(_ string, ca []byte) []byte {
			return append(append([]byte{}, ca...), []byte("extra\n")...)
		}, "invalid bundle CA"},
		{"second certificate appended", func(_ string, ca []byte) []byte {
			return append(append([]byte{}, ca...), ca...)
		}, "invalid bundle CA"},
		{"wrong PEM block type", func(_ string, ca []byte) []byte {
			block, _ := pem.Decode(ca)
			return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: block.Bytes})
		}, "invalid bundle CA"},
		{"unparseable certificate", func(string, []byte) []byte {
			return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("garbage")})
		}, "x509"},
		// The bundle's own leaf certificate is a valid certificate but not a CA.
		{"leaf certificate instead of CA", func(dir string, _ []byte) []byte {
			leaf, err := os.ReadFile(filepath.Join(dir, "cert.pem"))
			if err != nil {
				panic(err)
			}
			return leaf
		}, "invalid CA lifetime"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, m := prepared(t)
			dir := filepath.Join(state, "client")
			ca, err := os.ReadFile(filepath.Join(dir, "ca.pem"))
			if err != nil {
				t.Fatal(err)
			}
			withCA(t, dir, m, tc.ca(dir, ca))
			if _, err := LoadManifest(dir, true); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	// Prepare pins the manifest expiry to the CA's NotAfter. A manifest that
	// claims to outlive its CA must be refused, while the unaltered one loads.
	t.Run("manifest outlives CA", func(t *testing.T) {
		state, m := prepared(t)
		dir := filepath.Join(state, "client")
		if _, err := LoadManifest(dir, true); err != nil {
			t.Fatalf("unaltered bundle refused: %v", err)
		}
		m.Expires = m.Expires.Add(time.Second)
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		rewrite(t, filepath.Join(dir, "connection.json"), b)
		if _, err := LoadManifest(dir, true); err == nil || !strings.Contains(err.Error(), "invalid CA lifetime") {
			t.Fatalf("err = %v, want invalid CA lifetime", err)
		}
	})
}
