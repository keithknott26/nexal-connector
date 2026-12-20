package pager

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("helper pipe closed") }

func brokerFrame(op byte, page int) []byte {
	h := make([]byte, 5)
	h[0] = op
	binary.BigEndian.PutUint32(h[1:], uint32(page))
	return h
}

// A helper that exits or truncates a frame mid-packet must end the session with
// an error, and a truncated put must never reach the backing store.
func TestBrokerRefusesTruncatedFrames(t *testing.T) {
	for name, input := range map[string][]byte{
		"no opcode":          nil,
		"short completion":   append([]byte{'D'}, make([]byte, 31)...),
		"short page id":      {'G', 0, 0},
		"short put payload":  append(brokerFrame('P', 1), make([]byte, PageSize-1)...),
		"empty after header": brokerFrame('P', 1),
	} {
		c, _, _ := setup(t, 4)
		r := Report{CachePayloadLimitBytes: PageSize}
		err := Broker(context.Background(), c, bytes.NewReader(input), io.Discard, &r)
		if err == nil {
			t.Fatalf("%s: truncated frame accepted", name)
		}
		if st := c.Stats(); st.Puts != 0 || st.Gets != 0 {
			t.Fatalf("%s: truncated frame touched the store %+v", name, st)
		}
		if r.VerifiedBytes != 0 {
			t.Fatalf("%s: truncated frame reported verified bytes %+v", name, r)
		}
	}
}

// If the helper stops reading, the broker must report the failed status or page
// write instead of continuing as if the reply was delivered.
func TestBrokerReportsReplyWriteFailure(t *testing.T) {
	for _, op := range []byte{'G', 'P'} {
		c, _, _ := setup(t, 4)
		r := Report{CachePayloadLimitBytes: PageSize}
		input := brokerFrame(op, 0)
		if op == 'P' {
			input = append(input, Pattern(0)...)
		}
		err := Broker(context.Background(), c, bytes.NewReader(input), failingWriter{}, &r)
		if err == nil || !strings.Contains(err.Error(), "helper pipe closed") {
			t.Fatalf("%c: err %v, want reply write failure", op, err)
		}
	}
}

// The request budget bounds a helper that never sends a completion packet.
func TestBrokerStopsAtOperationLimit(t *testing.T) {
	c, _, _ := setup(t, 4)
	limit := c.Pages()*8 + 32
	var input bytes.Buffer
	for i := 0; i <= limit; i++ {
		input.Write(brokerFrame('G', 0))
	}
	r := Report{CachePayloadLimitBytes: PageSize}
	err := Broker(context.Background(), c, &input, io.Discard, &r)
	if err == nil || !strings.Contains(err.Error(), "operation limit exceeded") {
		t.Fatalf("err %v, want operation limit refusal", err)
	}
	if got := c.Stats().Gets; got != uint64(limit) {
		t.Fatalf("served %d gets, want exactly the limit %d", got, limit)
	}
	if r.VerifiedBytes != 0 {
		t.Fatalf("unbounded helper reported verified bytes %+v", r)
	}
}
