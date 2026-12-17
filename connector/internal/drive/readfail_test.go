package drive

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// failingReader yields some bytes and then an error whose text carries
// detail that must never reach the caller.
type failingReader struct {
	data string
	err  error
}

func (r *failingReader) Read(p []byte) (int, error) {
	if r.data != "" {
		n := copy(p, r.data)
		r.data = r.data[n:]
		return n, nil
	}
	return 0, r.err
}

func respWith(status int, body io.Reader) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(body)}
}

// A body that is cut off mid-read, or that is not the coordinator's error
// shape, yields only the status: no partial or unrecognised server text is
// echoed, and the transport error's detail does not leak.
func TestStatusErrorFallsBackToBareStatusOnUnreadableOrUnrecognisedBody(t *testing.T) {
	cases := map[string]io.Reader{
		"read error mid-body": &failingReader{
			data: `{"error":{"code":"quota","message":"over`,
			err:  errors.New("connection reset by https://secret.example/?token=abc"),
		},
		"plain text":           strings.NewReader("upstream \x1b[2J exploded"),
		"error is a string":    strings.NewReader(`{"error":"over quota"}`),
		"truncated JSON":       strings.NewReader(`{"error":{"code":"quota"`),
		"empty body":           strings.NewReader(""),
		"oversized error body": strings.NewReader(`{"error":{"code":"x","message":"` + strings.Repeat("a", 9<<10) + `"}}`),
	}
	for name, body := range cases {
		err := statusError(respWith(http.StatusBadGateway, body))
		se, ok := err.(*StatusError)
		if !ok {
			t.Fatalf("%s: statusError returned %T", name, err)
		}
		if se.Status != http.StatusBadGateway || se.Code != "" || se.Message != "" {
			t.Fatalf("%s: got %+v, want status only", name, se)
		}
		if got, want := se.Error(), "coordinator refused the request (HTTP 502)"; got != want {
			t.Fatalf("%s: Error() = %q, want %q", name, got, want)
		}
	}
}

// A response body that fails while being read is a transport failure, reported
// without the underlying error's URL or credential.
func TestDecodeJSONReportsReadFailureAsTransportErrorWithoutDetail(t *testing.T) {
	var out map[string]any
	err := decodeJSON(&failingReader{
		data: `{"a":`,
		err:  errors.New("read tcp https://secret.example/?token=abc: reset"),
	}, &out)
	if err == nil || err.Error() != "drive: cannot reach the coordinator" {
		t.Fatalf("decodeJSON read failure = %v, want transport error", err)
	}
	if out != nil {
		t.Fatalf("decodeJSON populated out on a failed read: %v", out)
	}
}

// The control-plane read is bounded: a body past 256 KiB is cut and therefore
// refused as invalid rather than read without limit.
func TestDecodeJSONRefusesBodyBeyondBound(t *testing.T) {
	var out struct {
		A string `json:"a"`
	}
	big := `{"a":"` + strings.Repeat("x", 256<<10) + `"}`
	err := decodeJSON(strings.NewReader(big), &out)
	if err == nil || err.Error() != "drive: invalid coordinator response" {
		t.Fatalf("decodeJSON oversized body = %v, want invalid response", err)
	}
	// Just under the bound is still accepted.
	ok := `{"a":"` + strings.Repeat("x", 256<<10-8) + `"}`
	if err := decodeJSON(strings.NewReader(ok), &out); err != nil || len(out.A) != 256<<10-8 {
		t.Fatalf("decodeJSON at the bound = %v (len %d), want accepted", err, len(out.A))
	}
}
