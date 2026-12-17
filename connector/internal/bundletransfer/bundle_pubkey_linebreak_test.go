package bundletransfer

import (
	"strings"
	"testing"
)

// base64's Strict decoder still skips CR and LF, so a receiver key carrying a
// line break decodes to the real key and passes the fingerprint check. Open
// compares the key's canonical encoding to the transfer's, so a bundle sealed
// to such a transfer could never be opened; Seal must refuse it up front.
func TestSealRefusesNonCanonicalReceiverKey(t *testing.T) {
	b, tx, key := fixture(t)
	fp := Fingerprint(key.EncapsulationKey().Bytes())
	for _, brk := range []string{"\n", "\r\n", "\r"} {
		bent := tx
		bent.PublicKey = tx.PublicKey[:64] + brk + tx.PublicKey[64:]
		if _, err := Seal(bent, fp, b); err == nil ||
			!strings.Contains(err.Error(), "fingerprint mismatch") {
			t.Fatalf("receiver key with %q sealed: %v", brk, err)
		}
	}
	if _, err := Seal(tx, fp, b); err != nil {
		t.Fatalf("canonical receiver key refused: %v", err)
	}
}
