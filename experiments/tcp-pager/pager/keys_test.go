package pager

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
)

// initClientKeys creates a fresh key tree and returns its client directory.
func initClientKeys(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "keys")
	if err := InitKeys(root); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root, "client")
}

func TestLoadTLSRefusesUnsafeDirectories(t *testing.T) {
	t.Run("group readable directory", func(t *testing.T) {
		dir := initClientKeys(t)
		if err := os.Chmod(dir, 0750); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadTLS(dir, false); err == nil {
			t.Fatal("accepted a directory readable by its group")
		}
	})
	t.Run("symlinked directory", func(t *testing.T) {
		dir := initClientKeys(t)
		link := filepath.Join(t.TempDir(), "client-link")
		if err := os.Symlink(dir, link); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadTLS(link, false); err == nil {
			t.Fatal("followed a symlinked key directory")
		}
	})
	t.Run("regular file instead of directory", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "not-a-dir")
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadTLS(path, false); err == nil {
			t.Fatal("accepted a regular file as the key directory")
		}
	})
	t.Run("missing directory", func(t *testing.T) {
		if _, err := LoadTLS(filepath.Join(t.TempDir(), "absent"), false); err == nil {
			t.Fatal("accepted a missing key directory")
		}
	})
}

func TestLoadTLSRefusesUnsafeOrBrokenFiles(t *testing.T) {
	for _, name := range []string{"ca.pem", "cert.pem", "key.pem"} {
		t.Run("missing "+name, func(t *testing.T) {
			dir := initClientKeys(t)
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadTLS(dir, false); err == nil {
				t.Fatalf("loaded without %s", name)
			}
		})
	}
	t.Run("oversized file", func(t *testing.T) {
		dir := initClientKeys(t)
		path := filepath.Join(dir, "ca.pem")
		ca, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		// Valid PEM padded past the 16 KiB bound: only the size check can refuse it.
		padded := append(ca, bytes.Repeat([]byte("\n"), 16385-len(ca))...)
		if err := os.WriteFile(path, padded, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadTLS(dir, false); err == nil {
			t.Fatal("accepted a key file above the size bound")
		}
	})
	t.Run("directory in place of file", func(t *testing.T) {
		dir := initClientKeys(t)
		path := filepath.Join(dir, "cert.pem")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadTLS(dir, false); err == nil {
			t.Fatal("accepted a directory as cert.pem")
		}
	})
	t.Run("corrupt CA", func(t *testing.T) {
		dir := initClientKeys(t)
		if err := os.WriteFile(filepath.Join(dir, "ca.pem"), []byte("not pem"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadTLS(dir, false); err == nil {
			t.Fatal("accepted a CA file with no certificate")
		}
	})
}

func TestTLSConfigRefusesMismatchedPair(t *testing.T) {
	k, err := NewKeys()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := TLSConfig(k.CA, k.ClientCert, k.ServerKey, false); err == nil {
		t.Fatal("accepted a certificate with another identity's private key")
	}
	if _, err := TLSConfig(nil, k.ClientCert, k.ClientKey, false); err == nil {
		t.Fatal("accepted an empty CA")
	}
}

func TestTLSConfigRoles(t *testing.T) {
	k, err := NewKeys()
	if err != nil {
		t.Fatal(err)
	}
	server, err := k.ServerTLS()
	if err != nil {
		t.Fatal(err)
	}
	if server.ClientCAs == nil || server.ClientAuth != tls.RequireAndVerifyClientCert {
		t.Fatalf("server does not require verified client certificates: %v", server.ClientAuth)
	}
	client, err := k.ClientTLS()
	if err != nil {
		t.Fatal(err)
	}
	if client.RootCAs == nil || client.ServerName != "nexal-donor" || client.InsecureSkipVerify {
		t.Fatal("client does not verify the donor against the pager CA")
	}
	for _, cfg := range []*tls.Config{server, client} {
		if cfg.MinVersion != tls.VersionTLS13 || cfg.MaxVersion != tls.VersionTLS13 ||
			len(cfg.CurvePreferences) != 1 || cfg.CurvePreferences[0] != tls.X25519MLKEM768 {
			t.Fatal("TLS config is not pinned to TLS 1.3 with the hybrid key exchange only")
		}
	}
}

func TestInitKeysRefusesMissingParent(t *testing.T) {
	if err := InitKeys(filepath.Join(t.TempDir(), "absent", "keys")); err == nil {
		t.Fatal("created keys under a missing parent")
	}
}

// Only the client directory is copied to the receiving Mac, so it must hold the
// client identity and never the donor's private key or server certificate; each
// leaf must also carry only the extended key usage of its role.
func TestInitKeysSeparatesDonorAndClientIdentities(t *testing.T) {
	root := filepath.Join(t.TempDir(), "keys")
	if err := InitKeys(root); err != nil {
		t.Fatal(err)
	}
	read := func(role, name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, role, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if !bytes.Equal(read("donor", "ca.pem"), read("client", "ca.pem")) {
		t.Fatal("donor and client were given different CAs")
	}
	if bytes.Equal(read("donor", "key.pem"), read("client", "key.pem")) {
		t.Fatal("client directory holds the donor's private key")
	}
	if bytes.Equal(read("donor", "cert.pem"), read("client", "cert.pem")) {
		t.Fatal("client directory holds the donor's certificate")
	}
	wantEKU := map[string]x509.ExtKeyUsage{"donor": x509.ExtKeyUsageServerAuth, "client": x509.ExtKeyUsageClientAuth}
	for role, eku := range wantEKU {
		block, _ := pem.Decode(read(role, "cert.pem"))
		if block == nil {
			t.Fatalf("%s cert.pem is not PEM", role)
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		if len(cert.ExtKeyUsage) != 1 || cert.ExtKeyUsage[0] != eku || cert.IsCA {
			t.Fatalf("%s certificate usage = %v (CA %v), want only %v", role, cert.ExtKeyUsage, cert.IsCA, eku)
		}
	}
	// Every file is created owner-only, not merely accepted by LoadTLS.
	for _, role := range []string{"donor", "client"} {
		for _, name := range []string{"ca.pem", "cert.pem", "key.pem"} {
			info, err := os.Stat(filepath.Join(root, role, name))
			if err != nil {
				t.Fatal(err)
			}
			if perm := info.Mode().Perm(); perm != 0600 {
				t.Fatalf("%s/%s mode = %o, want 600", role, name, perm)
			}
		}
	}
}
