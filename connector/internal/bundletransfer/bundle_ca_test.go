package bundletransfer

import (
	"encoding/json"
	"encoding/pem"
	"testing"
	"time"
)

// withCA returns a copy of good whose ca.pem is replaced and whose
// connection.json pins the new file's fingerprint, so the only thing wrong
// with the result is the CA itself rather than a fingerprint mismatch.
func withCA(t *testing.T, good Bundle, caPEM []byte) Bundle {
	t.Helper()
	b := Bundle{}
	for k, v := range good {
		b[k] = v
	}
	b["ca.pem"] = caPEM
	var m map[string]any
	if err := json.Unmarshal(good["connection.json"], &m); err != nil {
		t.Fatal(err)
	}
	m["caSHA256"] = Fingerprint(caPEM)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	b["connection.json"] = raw
	return b
}

// The pinned fingerprint only proves which bytes were sent; Validate must
// still refuse a ca.pem that is not exactly one usable CA certificate.
func TestValidateRejectsUnusableCA(t *testing.T) {
	good, _, _ := fixture(t)
	if err := Validate(good); err != nil {
		t.Fatalf("baseline rejected: %v", err)
	}
	block, _ := pem.Decode(good["ca.pem"])
	if block == nil {
		t.Fatal("fixture ca.pem is not PEM")
	}
	cases := map[string][]byte{
		"not pem":        []byte("not a certificate"),
		"wrong type":     pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: block.Bytes}),
		"trailing block": append(append([]byte{}, good["ca.pem"]...), good["cert.pem"]...),
		"garbage der":    pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte{0x30, 0x03, 0x02, 0x01, 0x01}}),
		"leaf as ca":     good["cert.pem"],
	}
	for name, caPEM := range cases {
		if err := Validate(withCA(t, good, caPEM)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Trailing whitespace after the single block is harmless and must not be
	// mistaken for smuggled extra content.
	padded := append(append([]byte{}, good["ca.pem"]...), "\n\n  \n"...)
	if err := Validate(withCA(t, good, padded)); err != nil {
		t.Errorf("whitespace-padded CA rejected: %v", err)
	}
}

// A bundle must not promise more life than its CA has, even when the client
// certificate itself would outlive the stated expiry.
func TestValidateRejectsExpiryBeyondCA(t *testing.T) {
	// leafBundle issues under a one-hour CA; the leaf lives two hours.
	if err := Validate(leafBundle(t, 2*time.Hour, 90*time.Minute)); err == nil {
		t.Fatal("accepted a bundle whose stated expiry outlives its CA")
	}
	if err := Validate(leafBundle(t, 2*time.Hour, 30*time.Minute)); err != nil {
		t.Fatalf("rejected a bundle within its CA lifetime: %v", err)
	}
}
