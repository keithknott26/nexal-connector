package bundletransfer

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"testing"
	"time"
)

// leafBundle builds credentials whose client certificate expires leafLife from
// now under a one-hour CA, with connection.json promising statedLife.
func leafBundle(t *testing.T, leafLife, statedLife time.Duration) Bundle {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), IsCA: true,
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, pub, priv)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: now.Add(-time.Minute),
		NotAfter: now.Add(leafLife), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca, pub, priv)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	b := Bundle{
		"ca.pem":   pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		"cert.pem": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		"key.pem":  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk}),
	}
	b["connection.json"], err = json.Marshal(map[string]any{"schemaVersion": 1, "pages": 64,
		"endpoint": "192.168.1.20:9443", "caSHA256": Fingerprint(b["ca.pem"]),
		"expiresAt": now.Add(statedLife).UTC()})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A bundle must not promise more life than its client certificate has: the CA
// outliving the stated expiry is not enough when the certificate the receiver
// actually presents dies first.
func TestValidateRejectsExpiryBeyondClientCertificate(t *testing.T) {
	if err := Validate(leafBundle(t, 10*time.Minute, 30*time.Minute)); err == nil {
		t.Fatal("accepted a bundle whose stated expiry outlives its client certificate")
	}
	if err := Validate(leafBundle(t, 30*time.Minute, 10*time.Minute)); err != nil {
		t.Fatalf("rejected a bundle whose client certificate outlives its stated expiry: %v", err)
	}
}
