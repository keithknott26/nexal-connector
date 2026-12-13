package remoteinference

import (
	"crypto/ecdh"
	"crypto/rand"
	"testing"
)

// Open must refuse anything that is not exactly what Seal produced for this key: missing key, undecodable
// input, a truncated box, a flipped ciphertext byte, and a swapped sender key. None may panic or return text.
func TestOpenRefusesMalformedAndTamperedInput(t *testing.T) {
	priv, _ := ecdh.X25519().GenerateKey(rand.Reader)
	sender, sealed, err := Seal(PublicKey(priv), "rpa_SECRET")
	if err != nil {
		t.Fatal(err)
	}
	box, _ := b64.DecodeString(sealed)
	flipped := append([]byte(nil), box...)
	flipped[len(flipped)-1] ^= 0xff
	otherSender, _, _ := Seal(PublicKey(priv), "x")

	cases := map[string]struct {
		priv           *ecdh.PrivateKey
		sender, sealed string
	}{
		"nil private key":      {nil, sender, sealed},
		"bad sender base64":    {priv, "!!!", sealed},
		"bad sealed base64":    {priv, sender, "!!!"},
		"short sender key":     {priv, b64.EncodeToString([]byte("short")), sealed},
		"truncated box":        {priv, sender, b64.EncodeToString(box[:10])},
		"empty box":            {priv, sender, ""},
		"flipped ciphertext":   {priv, sender, b64.EncodeToString(flipped)},
		"different sender key": {priv, otherSender, sealed},
	}
	for name, c := range cases {
		if got, err := Open(c.priv, c.sender, c.sealed); err == nil || got != "" {
			t.Errorf("%s: want an error and no text, got %q %v", name, got, err)
		}
	}
}

// Seal must refuse a recipient key that is not a usable X25519 public key — a wrong length, or the all-zero
// low-order point whose shared secret would be all zeros and so known to anyone — rather than sealing the
// secret to it. The error must be the generic one and never echo the secret.
func TestSealRefusesUnusableRecipientKeys(t *testing.T) {
	cases := map[string]string{
		"short key":       b64.EncodeToString(make([]byte, 31)),
		"long key":        b64.EncodeToString(make([]byte, 33)),
		"empty key":       "",
		"low-order point": b64.EncodeToString(make([]byte, 32)),
	}
	for name, key := range cases {
		sender, sealed, err := Seal(key, "rpa_SECRET")
		if err == nil || err.Error() != "invalid recipient key" || sender != "" || sealed != "" {
			t.Errorf("%s: want only \"invalid recipient key\", got %q %q %v", name, sender, sealed, err)
		}
	}
}

// Each Seal uses a fresh sender key and nonce, so sealing the same secret twice never produces the same
// output, and both still open to the original secret.
func TestSealUsesFreshSenderKeyEachCall(t *testing.T) {
	priv, _ := ecdh.X25519().GenerateKey(rand.Reader)
	s1, b1, err1 := Seal(PublicKey(priv), "rpa_SECRET")
	s2, b2, err2 := Seal(PublicKey(priv), "rpa_SECRET")
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	if s1 == s2 || b1 == b2 {
		t.Fatal("two seals of the same secret reused a sender key or ciphertext")
	}
	for _, c := range [][2]string{{s1, b1}, {s2, b2}} {
		if got, err := Open(priv, c[0], c[1]); err != nil || got != "rpa_SECRET" {
			t.Fatalf("Open = %q %v, want the secret", got, err)
		}
	}
}
