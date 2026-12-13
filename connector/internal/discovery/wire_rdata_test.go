package discovery

import (
	"encoding/binary"
	"strings"
	"testing"
)

// answerPacket builds a response carrying one IN answer of rtype with rdata,
// followed by trailing bytes that sit outside the record's declared rdata.
func answerPacket(rtype uint16, rdata, trailing []byte) []byte {
	buf := append(header(flagResponse, 0, 1, 0, 0), name("Host", "local")...)
	buf = binary.BigEndian.AppendUint16(buf, rtype)
	buf = append(buf, 0, 1, 0, 0, 0, 60) // class IN, ttl 60
	buf = binary.BigEndian.AppendUint16(buf, uint16(len(rdata)))
	buf = append(buf, rdata...)
	return append(buf, trailing...)
}

// Each typed rdata decoder must stay inside its declared length: a name that
// only terminates in the bytes after the record, a short SRV header, or an
// address of the wrong width is refused rather than read from its neighbour.
func TestDecodeRecordRejectsRdataThatViolatesItsType(t *testing.T) {
	tooManyTXT := make([]byte, 0, maxTXTStrings+1)
	for range maxTXTStrings + 1 {
		tooManyTXT = append(tooManyTXT, 0) // empty strings: one byte each
	}
	for _, tc := range []struct {
		name string
		pkt  []byte
	}{
		// The PTR target's terminating zero lies after the rdata.
		{"ptr name overruns rdata", answerPacket(typePTR, []byte{1, 'a'}, []byte{0})},
		{"ptr hostile name", answerPacket(typePTR, []byte{0x80, 0x01}, nil)},
		{"srv shorter than fixed header", answerPacket(typeSRV, []byte{0, 0, 0, 0, 0x24, 0x0f}, nil)},
		{"srv target overruns rdata", answerPacket(typeSRV, []byte{0, 0, 0, 0, 0x24, 0x0f, 1, 'a'}, []byte{0})},
		{"a with five bytes", answerPacket(typeA, []byte{10, 0, 0, 1, 0}, nil)},
		{"aaaa with four bytes", answerPacket(typeAAAA, []byte{10, 0, 0, 1}, nil)},
		{"txt longer than bound", answerPacket(typeTXT, make([]byte, maxTXTBytes+1), nil)},
		{"txt with too many strings", answerPacket(typeTXT, tooManyTXT, nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := decodeMessage(tc.pkt); err != ErrMalformed {
				t.Fatalf("want ErrMalformed, got %v", err)
			}
		})
	}
}

// Unknown record types are skipped without failing the message, and owner
// names are folded to lowercase so later comparisons are case-insensitive.
func TestDecodeRecordSkipsUnknownTypeAndFoldsCase(t *testing.T) {
	m, err := decodeMessage(answerPacket(99, []byte("opaque"), nil))
	if err != nil {
		t.Fatalf("unknown type rejected: %v", err)
	}
	if len(m.answers) != 1 {
		t.Fatalf("answers = %+v", m.answers)
	}
	rr := m.answers[0]
	if rr.name != "host.local." || rr.rtype != 99 || rr.ptr != "" || rr.txt != nil || rr.addr.IsValid() {
		t.Fatalf("unknown record decoded as %+v", rr)
	}

	// The largest legal TXT rdata, made of maxTXTStrings strings, is accepted.
	var txt []byte
	per := maxTXTBytes/maxTXTStrings - 1
	for range maxTXTStrings {
		txt = append(txt, byte(per))
		txt = append(txt, strings.Repeat("k", per)...)
	}
	if len(txt) != maxTXTBytes {
		t.Fatalf("fixture is %d bytes, want %d", len(txt), maxTXTBytes)
	}
	m, err = decodeMessage(answerPacket(typeTXT, txt, nil))
	if err != nil || len(m.answers[0].txt) != maxTXTStrings {
		t.Fatalf("maximal TXT: err %v answers %+v", err, m)
	}
}
