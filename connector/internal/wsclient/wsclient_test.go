package wsclient

import (
	"bufio"
	"context"
	"crypto/sha1"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// These tests run a REAL upgrade against httptest: the server side below is a
// minimal, test-only RFC 6455 peer written independently of the client code, so
// a bug that is symmetric in both halves cannot hide (the Accept proof is
// computed here from the RFC's GUID, not by calling AcceptKey).

const rfcGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

type peer struct {
	conn net.Conn
	rw   *bufio.ReadWriter
	t    *testing.T
}

// serverFrame writes an UNMASKED server frame.
func (p *peer) frame(fin bool, op byte, payload []byte) {
	b0 := op
	if fin {
		b0 |= 0x80
	}
	h := []byte{b0}
	switch n := len(payload); {
	case n <= 125:
		h = append(h, byte(n))
	case n <= 0xFFFF:
		h = append(h, 126, byte(n>>8), byte(n))
	default:
		h = append(h, 127)
		h = binary.BigEndian.AppendUint64(h, uint64(n))
	}
	_, _ = p.rw.Write(append(h, payload...))
	_ = p.rw.Flush()
}

// read reads one CLIENT frame, asserting it is masked, and returns it unmasked.
func (p *peer) read() (op byte, payload []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(p.rw, h[:]); err != nil {
		return 0, nil, err
	}
	if h[1]&0x80 == 0 {
		p.t.Error("client frame was not masked")
	}
	n := uint64(h[1] & 0x7F)
	if n == 126 {
		var e [2]byte
		_, _ = io.ReadFull(p.rw, e[:])
		n = uint64(binary.BigEndian.Uint16(e[:]))
	} else if n == 127 {
		var e [8]byte
		_, _ = io.ReadFull(p.rw, e[:])
		n = binary.BigEndian.Uint64(e[:])
	}
	var mask [4]byte
	if _, err = io.ReadFull(p.rw, mask[:]); err != nil {
		return 0, nil, err
	}
	payload = make([]byte, n)
	if _, err = io.ReadFull(p.rw, payload); err != nil {
		return 0, nil, err
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return h[0] & 0x0F, payload, nil
}

type serverOpts struct {
	badAccept  bool
	status     int
	wantBearer string
}

func upgradeHandler(t *testing.T, o serverOpts, script func(*peer)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if o.wantBearer != "" && r.Header.Get("Authorization") != "Bearer "+o.wantBearer {
			w.WriteHeader(401)
			return
		}
		if o.status != 0 {
			w.WriteHeader(o.status)
			return
		}
		if r.Header.Get("Sec-WebSocket-Version") != "13" || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			t.Error("client did not send a websocket upgrade")
			w.WriteHeader(400)
			return
		}
		key := r.Header.Get("Sec-WebSocket-Key")
		if key == "" {
			t.Error("missing key")
		}
		accept := acceptFor(key)
		if o.badAccept {
			accept = acceptFor("not-the-key")
		}
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n")
		_ = rw.Flush()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		script(&peer{conn: conn, rw: rw, t: t})
	})
}

// acceptFor is computed here from the RFC's GUID, independently of AcceptKey.
func acceptFor(key string) string {
	h := sha1.Sum([]byte(key + rfcGUID))
	return base64.StdEncoding.EncodeToString(h[:])
}

func TestAcceptKeyMatchesRFCExample(t *testing.T) {
	// The worked example in RFC 6455 §1.3.
	if AcceptKey("dGhlIHNhbXBsZSBub25jZQ==") != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatal("AcceptKey does not match the RFC 6455 §1.3 example")
	}
}

func dialPlain(t *testing.T, srv *httptest.Server, bearer string) (*Conn, error) {
	t.Helper()
	h := http.Header{}
	if bearer != "" {
		h.Set("Authorization", "Bearer "+bearer)
	}
	return Dial(context.Background(), Options{URL: srv.URL + "/api/v2/hosts/events", Header: h,
		AllowLoopbackHTTP: true, HandshakeTimeout: 3 * time.Second})
}

func TestRoundTripFragmentsPingAndClose(t *testing.T) {
	done := make(chan struct{})
	srv := httptest.NewServer(upgradeHandler(t, serverOpts{wantBearer: "tok"}, func(p *peer) {
		defer close(done)
		// Client "ping" text frame arrives masked.
		op, payload, err := p.read()
		if err != nil || op != opText || string(payload) != "ping" {
			t.Errorf("server got op=%d payload=%q err=%v", op, payload, err)
		}
		p.frame(true, opText, []byte(`{"v":1}`))
		// Fragmented message with a control ping in the middle (§5.4).
		p.frame(false, opText, []byte("hel"))
		p.frame(true, opPing, []byte("abc"))
		p.frame(false, opContinuation, []byte("lo "))
		p.frame(true, opContinuation, []byte("world"))
		// The client must answer the ping with a pong echoing the payload.
		op, payload, err = p.read()
		if err != nil || op != opPong || string(payload) != "abc" {
			t.Errorf("expected pong abc, got op=%d payload=%q err=%v", op, payload, err)
		}
		// A 16-bit length frame.
		p.frame(true, opBinary, make([]byte, 300))
		close4001 := []byte{0x0F, 0xA1}
		p.frame(true, opClose, append(close4001, []byte("removed")...))
		op, payload, err = p.read()
		if err != nil || op != opClose || len(payload) < 2 || binary.BigEndian.Uint16(payload) != 4001 {
			t.Errorf("client did not echo close 4001: op=%d payload=%v err=%v", op, payload, err)
		}
	}))
	defer srv.Close()
	c, err := dialPlain(t, srv, "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.WriteText([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	typ, msg, err := c.ReadMessage()
	if err != nil || typ != TextMessage || string(msg) != `{"v":1}` {
		t.Fatalf("first message: %v %q %v", typ, msg, err)
	}
	typ, msg, err = c.ReadMessage()
	if err != nil || typ != TextMessage || string(msg) != "hello world" {
		t.Fatalf("reassembled message: %v %q %v", typ, msg, err)
	}
	typ, msg, err = c.ReadMessage()
	if err != nil || typ != BinaryMessage || len(msg) != 300 {
		t.Fatalf("binary message: %v %d %v", typ, len(msg), err)
	}
	_, _, err = c.ReadMessage()
	var ce *CloseError
	if !errors.As(err, &ce) || ce.Code != 4001 || ce.Reason != "removed" {
		t.Fatalf("want CloseError 4001, got %v", err)
	}
	if err := c.WriteText([]byte("ping")); !errors.Is(err, ErrClosed) {
		t.Fatalf("write after close = %v, want ErrClosed", err)
	}
	<-done
}

func TestHandshakeRejections(t *testing.T) {
	t.Run("bad accept", func(t *testing.T) {
		srv := httptest.NewServer(upgradeHandler(t, serverOpts{badAccept: true}, func(*peer) {}))
		defer srv.Close()
		if _, err := dialPlain(t, srv, ""); !errors.Is(err, ErrProtocol) {
			t.Fatalf("want ErrProtocol, got %v", err)
		}
	})
	t.Run("unauthorized", func(t *testing.T) {
		srv := httptest.NewServer(upgradeHandler(t, serverOpts{wantBearer: "right"}, func(*peer) {}))
		defer srv.Close()
		_, err := dialPlain(t, srv, "wrong")
		var he *HandshakeError
		if !errors.As(err, &he) || he.Status != 401 {
			t.Fatalf("want HandshakeError 401, got %v", err)
		}
		if strings.Contains(err.Error(), "wrong") || strings.Contains(err.Error(), srv.URL) {
			t.Fatal("handshake error leaked the token or URL")
		}
	})
	t.Run("not found is not followed or read", func(t *testing.T) {
		srv := httptest.NewServer(upgradeHandler(t, serverOpts{status: 404}, func(*peer) {}))
		defer srv.Close()
		var he *HandshakeError
		if _, err := dialPlain(t, srv, ""); !errors.As(err, &he) || he.Status != 404 {
			t.Fatalf("want 404, got %v", err)
		}
	})
	t.Run("redirect is refused", func(t *testing.T) {
		srv := httptest.NewServer(upgradeHandler(t, serverOpts{status: 307}, func(*peer) {}))
		defer srv.Close()
		var he *HandshakeError
		if _, err := dialPlain(t, srv, ""); !errors.As(err, &he) || he.Status != 307 {
			t.Fatalf("want 307 refusal, got %v", err)
		}
	})
	t.Run("negotiated extension", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, rw, _ := w.(http.Hijacker).Hijack()
			defer conn.Close()
			_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Extensions: permessage-deflate\r\nSec-WebSocket-Accept: " +
				AcceptKey(r.Header.Get("Sec-WebSocket-Key")) + "\r\n\r\n")
			_ = rw.Flush()
		}))
		defer srv.Close()
		if _, err := dialPlain(t, srv, ""); !errors.Is(err, ErrProtocol) {
			t.Fatalf("want ErrProtocol, got %v", err)
		}
	})
}

func TestOriginPolicy(t *testing.T) {
	cases := []Options{
		{URL: "http://127.0.0.1:1/x"},                                                  // http without the dev flag
		{URL: "http://example.com/x", AllowLoopbackHTTP: true},                         // http to a non-loopback host
		{URL: "http://localhost:1/x", AllowLoopbackHTTP: true},                         // names are not numeric loopback
		{URL: "ws://127.0.0.1:1/x", AllowLoopbackHTTP: true},                           // callers pass http(s) only
		{URL: "https://user:pw@example.com/x"},                                         // credentials in URL
		{URL: "https://example.com/x", Header: http.Header{"X": {"a\r\nInjected: 1"}}}, // header split
	}
	for _, o := range cases {
		o.HandshakeTimeout = time.Second
		if _, err := Dial(context.Background(), o); err == nil {
			t.Errorf("Dial(%q) succeeded; want refusal", o.URL)
		}
	}
}

// TestDialRejectsMalformedHeaderNames pins that a request header is refused
// before any network activity: the error is the validation message, never a
// dial failure, so the check cannot silently pass by way of an unreachable host.
func TestDialRejectsMalformedHeaderNames(t *testing.T) {
	bad := []http.Header{
		{"": {"v"}},
		{"X Y": {"v"}},
		{"X\tY": {"v"}},
		{"X:Y": {"v"}},
		{"X\r\nY": {"v"}},
		{"X(Y)": {"v"}},
		{"Ünicode": {"v"}},
		{"X": {"a\r\nInjected: 1"}},
		{"X": {"a\nb"}},
	}
	for _, h := range bad {
		_, err := Dial(context.Background(), Options{URL: "https://127.0.0.1:1/x", Header: h, HandshakeTimeout: time.Second})
		if err == nil || err.Error() != "invalid websocket request header" {
			t.Errorf("Dial with header %q: got %v, want the header validation error", h, err)
		}
	}
	for _, name := range []string{"Authorization", "X-Nexal-Host", "x_custom.v1", "A!#$%&'*+-.^_`|~9"} {
		if !validHeaderName(name) {
			t.Errorf("validHeaderName(%q) = false; want true", name)
		}
	}
}

func TestTLSUpgrade(t *testing.T) {
	srv := httptest.NewTLSServer(upgradeHandler(t, serverOpts{}, func(p *peer) {
		p.frame(true, opText, []byte("over tls"))
		_, _, _ = p.read() // wait for the client's close
	}))
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	tlsCfg := srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tlsCfg.RootCAs = pool
	c, err := Dial(context.Background(), Options{URL: srv.URL + "/events", TLSConfig: tlsCfg, HandshakeTimeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, msg, err := c.ReadMessage(); err != nil || string(msg) != "over tls" {
		t.Fatalf("got %q %v", msg, err)
	}
}

func TestProtocolViolations(t *testing.T) {
	cases := map[string]struct {
		script func(*peer)
		want   error
	}{
		"oversized frame": {func(p *peer) { p.frame(true, opText, make([]byte, 2048)) }, ErrMessageTooBig},
		"oversized fragments": {func(p *peer) {
			p.frame(false, opText, make([]byte, 600))
			p.frame(true, opContinuation, make([]byte, 600))
		}, ErrMessageTooBig},
		"forged huge length": {func(p *peer) {
			_, _ = p.rw.Write([]byte{0x81, 127, 0x3F, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})
			_ = p.rw.Flush()
		}, ErrMessageTooBig},
		"masked server frame": {func(p *peer) {
			_, _ = p.rw.Write([]byte{0x81, 0x81, 1, 2, 3, 4, 'x' ^ 1})
			_ = p.rw.Flush()
		}, ErrProtocol},
		"reserved bit":        {func(p *peer) { p.frame(true, opText|0x40, []byte("x")) }, ErrProtocol},
		"invalid utf8":        {func(p *peer) { p.frame(true, opText, []byte{0xff, 0xfe}) }, ErrProtocol},
		"orphan continuation": {func(p *peer) { p.frame(true, opContinuation, []byte("x")) }, ErrProtocol},
		"fragmented control":  {func(p *peer) { p.frame(false, opPing, []byte("x")) }, ErrProtocol},
		"unknown opcode":      {func(p *peer) { p.frame(true, 0x3, []byte("x")) }, ErrProtocol},
		// 0xB..0xF are reserved CONTROL opcodes: they pass the control-frame
		// size/FIN checks in readFrame and must still be refused by opcode.
		"reserved control opcode": {func(p *peer) { p.frame(true, 0xB, []byte("x")) }, ErrProtocol},
		// UTF-8 is checked on the reassembled message, so an invalid byte in a
		// later fragment is caught even though the first fragment was clean.
		"invalid utf8 in a continuation": {func(p *peer) {
			p.frame(false, opText, []byte("ok"))
			p.frame(true, opContinuation, []byte{0xff})
		}, ErrProtocol},
		"bad close code": {func(p *peer) { p.frame(true, opClose, []byte{0x03, 0xED}) }, ErrProtocol}, // 1005 on the wire
		"non-minimal 16-bit length": {func(p *peer) {
			_, _ = p.rw.Write(append([]byte{0x81, 126, 0, 5}, "hello"...))
			_ = p.rw.Flush()
		}, ErrProtocol},
		"non-minimal 64-bit length": {func(p *peer) {
			_, _ = p.rw.Write(append([]byte{0x81, 127, 0, 0, 0, 0, 0, 0, 0, 5}, "hello"...))
			_ = p.rw.Flush()
		}, ErrProtocol},
		"oversized control frame": {func(p *peer) { p.frame(true, opPing, make([]byte, 126)) }, ErrProtocol},
		"one-byte close payload":  {func(p *peer) { p.frame(true, opClose, []byte{0x03}) }, ErrProtocol},
		"close reason not utf8":   {func(p *peer) { p.frame(true, opClose, []byte{0x03, 0xE8, 0xff}) }, ErrProtocol},
		"data frame inside fragmented message": {func(p *peer) {
			p.frame(false, opText, []byte("a"))
			p.frame(true, opText, []byte("b"))
		}, ErrProtocol},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(upgradeHandler(t, serverOpts{}, func(p *peer) {
				tc.script(p)
				_, _, _ = p.read() // the client's close frame
			}))
			defer srv.Close()
			c, err := Dial(context.Background(), Options{URL: srv.URL, AllowLoopbackHTTP: true, MaxMessageBytes: 1024})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
			_, _, err = c.ReadMessage()
			if tc.want == ErrProtocol && errors.Is(err, ErrMessageTooBig) || !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestReadDeadline(t *testing.T) {
	srv := httptest.NewServer(upgradeHandler(t, serverOpts{}, func(p *peer) { time.Sleep(500 * time.Millisecond) }))
	defer srv.Close()
	c, err := dialPlain(t, srv, "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	_, _, err = c.ReadMessage()
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("want timeout, got %v", err)
	}
}

func TestValidReceivedCloseCodeFollowsRFCSection74(t *testing.T) {
	for code, want := range map[int]bool{
		999: false, 1000: true, 1003: true, 1004: false, 1005: false, 1006: false,
		1007: true, 1011: true, 1014: true, 1015: false, 2999: false,
		3000: true, 4999: true, 5000: false, 0: false, -1: false,
	} {
		if got := validReceivedCloseCode(code); got != want {
			t.Errorf("validReceivedCloseCode(%d) = %v, want %v", code, got, want)
		}
	}
}

func TestHeaderHasTokenIsCaseInsensitiveAcrossValuesAndCommas(t *testing.T) {
	h := http.Header{}
	h.Add("Connection", "keep-alive, Upgrade")
	h.Add("Connection", "close")
	for _, tok := range []string{"upgrade", "UPGRADE", "keep-alive", "close"} {
		if !headerHasToken(h, "connection", tok) {
			t.Errorf("token %q not found", tok)
		}
	}
	if headerHasToken(h, "Connection", "upgrad") {
		t.Error("partial token must not match")
	}
	if headerHasToken(h, "Upgrade", "websocket") {
		t.Error("absent header must not match")
	}
}

func TestErrorTypesCarryOnlyCodesNotServerText(t *testing.T) {
	he := &HandshakeError{Status: 403}
	if got := he.Error(); got != "websocket upgrade refused (HTTP 403)" {
		t.Errorf("HandshakeError = %q", got)
	}
	ce := &CloseError{Code: 4001, Reason: "secret-server-text"}
	if got := ce.Error(); got != "websocket closed by peer (code 4001)" || strings.Contains(got, "secret") {
		t.Errorf("CloseError = %q", got)
	}
	if !isHandshakeError(fmt.Errorf("dial: %w", he)) || isHandshakeError(ce) || isHandshakeError(nil) {
		t.Error("isHandshakeError must match only wrapped HandshakeError")
	}
}

func TestWriteTextRejectsOversizeAndInvalidUTF8(t *testing.T) {
	c := &Conn{max: 8}
	if err := c.WriteText(make([]byte, 9)); !errors.Is(err, ErrMessageTooBig) {
		t.Fatalf("oversize write = %v, want ErrMessageTooBig", err)
	}
	if err := c.WriteText([]byte{0xff, 0xfe}); err == nil || !strings.Contains(err.Error(), "UTF-8") {
		t.Fatalf("invalid UTF-8 write = %v, want UTF-8 error", err)
	}
}

func TestWriteFrameLengthEncodings(t *testing.T) {
	for _, size := range []int{125, 126, 65535, 65536} {
		client, server := net.Pipe()
		c := &Conn{conn: client, max: 1 << 20}
		payload := make([]byte, size)
		for i := range payload {
			payload[i] = byte(i)
		}
		errc := make(chan error, 1)
		go func() { errc <- c.writeFrame(opBinary, payload) }()
		br := bufio.NewReader(server)
		hdr := make([]byte, 2)
		if _, err := io.ReadFull(br, hdr); err != nil {
			t.Fatal(err)
		}
		if hdr[0] != 0x80|opBinary || hdr[1]&0x80 == 0 {
			t.Fatalf("size %d: bad header % x (want FIN+binary, masked)", size, hdr)
		}
		var n int
		switch l := hdr[1] & 0x7f; l {
		case 126:
			b := make([]byte, 2)
			io.ReadFull(br, b)
			n = int(binary.BigEndian.Uint16(b))
		case 127:
			b := make([]byte, 8)
			io.ReadFull(br, b)
			n = int(binary.BigEndian.Uint64(b))
		default:
			n = int(l)
		}
		if n != size {
			t.Fatalf("size %d: encoded length %d", size, n)
		}
		mask := make([]byte, 4)
		io.ReadFull(br, mask)
		body := make([]byte, n)
		if _, err := io.ReadFull(br, body); err != nil {
			t.Fatal(err)
		}
		for i := range body {
			if body[i]^mask[i%4] != payload[i] {
				t.Fatalf("size %d: payload mismatch at %d", size, i)
			}
		}
		if err := <-errc; err != nil {
			t.Fatal(err)
		}
		client.Close()
		server.Close()
	}
}

// stallingConn accepts only the first few bytes of the first write and then
// fails it, the way a socket does when the write deadline expires mid-frame.
// Later writes succeed, as they would once the deadline is renewed.
type stallingConn struct {
	net.Conn
	wrote  []byte
	failed bool
}

func (s *stallingConn) Write(p []byte) (int, error) {
	if !s.failed {
		s.failed = true
		n := min(3, len(p))
		s.wrote = append(s.wrote, p[:n]...)
		return n, os.ErrDeadlineExceeded
	}
	s.wrote = append(s.wrote, p...)
	return len(p), nil
}
func (s *stallingConn) SetWriteDeadline(time.Time) error { return nil }
func (s *stallingConn) Close() error                     { return nil }

func TestFailedWriteStopsLaterFramesFromSplicingIntoIt(t *testing.T) {
	raw := &stallingConn{}
	c := &Conn{conn: raw, max: 1 << 10}
	if err := c.WriteText([]byte("host details")); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("first write = %v, want the socket's own error", err)
	}
	partial := len(raw.wrote)
	if err := c.WriteText([]byte("ping")); !errors.Is(err, ErrClosed) {
		t.Fatalf("write after a failed write = %v, want ErrClosed", err)
	}
	if err := c.writeFrame(opPong, nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("pong after a failed write = %v, want ErrClosed", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close after a failed write = %v", err)
	}
	if len(raw.wrote) != partial {
		t.Fatalf("%d bytes followed the unfinished frame", len(raw.wrote)-partial)
	}
}

// An unsolicited pong (§5.5.3) must be discarded without ending the read, even
// when it arrives between the fragments of a data message.
func TestUnsolicitedPongIsDiscardedMidFragment(t *testing.T) {
	srv := httptest.NewServer(upgradeHandler(t, serverOpts{}, func(p *peer) {
		p.frame(true, opPong, []byte("hb"))
		p.frame(false, opText, []byte("hel"))
		p.frame(true, opPong, nil)
		p.frame(true, opContinuation, []byte("lo"))
		_, _, _ = p.read() // the client's close frame
	}))
	defer srv.Close()
	c, err := dialPlain(t, srv, "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	mt, msg, err := c.ReadMessage()
	if err != nil || mt != TextMessage || string(msg) != "hello" {
		t.Fatalf("got (%v, %q, %v), want (text, \"hello\", nil)", mt, msg, err)
	}
}

// §5.6 / §8.1: a text message is UTF-8 as a whole, not per frame, so a
// multi-byte character split across two fragments must be reassembled and
// accepted rather than refused because the first fragment ends mid-sequence.
func TestUTF8CharacterSplitAcrossFragmentsIsAccepted(t *testing.T) {
	srv := httptest.NewServer(upgradeHandler(t, serverOpts{}, func(p *peer) {
		p.frame(false, opText, []byte{'c', 'a', 'f', 0xC3}) // "caf" + first byte of "é"
		p.frame(true, opContinuation, []byte{0xA9})         // second byte of "é"
		_, _, _ = p.read()                                  // the client's close frame
	}))
	defer srv.Close()
	c, err := dialPlain(t, srv, "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	mt, msg, err := c.ReadMessage()
	if err != nil || mt != TextMessage || string(msg) != "café" {
		t.Fatalf("got (%v, %q, %v), want (text, \"café\", nil)", mt, msg, err)
	}
}

// A connection cut inside a frame header or payload is a transport failure,
// not a protocol violation: the read error must be io.ErrUnexpectedEOF and must
// not be reported as ErrProtocol or ErrMessageTooBig.
func TestTruncatedFrameReturnsUnexpectedEOF(t *testing.T) {
	cases := map[string][]byte{
		"16-bit length cut": {0x81, 126, 0x01},
		"64-bit length cut": {0x81, 127, 0, 0, 0, 0},
		"payload cut":       {0x81, 5, 'h', 'e'},
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(upgradeHandler(t, serverOpts{}, func(p *peer) {
				_, _ = p.rw.Write(raw)
				_ = p.rw.Flush()
				// Returning closes the hijacked socket mid-frame.
			}))
			defer srv.Close()
			c, err := dialPlain(t, srv, "")
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
			_, _, err = c.ReadMessage()
			if !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("got %v, want io.ErrUnexpectedEOF", err)
			}
			if errors.Is(err, ErrProtocol) || errors.Is(err, ErrMessageTooBig) {
				t.Fatalf("truncation misreported as a protocol error: %v", err)
			}
		})
	}
}

// rawUpgradeServer accepts one connection on a bare listener, hands the parsed
// request to inspect, and writes response verbatim. A bare listener (not
// httptest) is used so duplicated header lines reach inspect unmerged.
func rawUpgradeServer(t *testing.T, inspect func(*http.Request), response func(key string) string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		req, err := http.ReadRequest(bufio.NewReader(conn))
		if err != nil {
			t.Errorf("server could not parse upgrade request: %v", err)
			return
		}
		if inspect != nil {
			inspect(req)
		}
		_, _ = io.WriteString(conn, response(req.Header.Get("Sec-WebSocket-Key")))
	}()
	return "http://" + ln.Addr().String()
}

func TestCallerHeadersCannotOverrideHandshakeHeaders(t *testing.T) {
	inspected := make(chan struct{})
	url := rawUpgradeServer(t, func(r *http.Request) {
		defer close(inspected)
		if r.Host != "" && strings.Contains(r.Host, "evil") {
			t.Errorf("caller Host override reached the server: %q", r.Host)
		}
		for _, name := range []string{"Upgrade", "Connection", "Sec-WebSocket-Key", "Sec-WebSocket-Version"} {
			if got := r.Header.Values(name); len(got) != 1 {
				t.Errorf("%s sent %d times (%q), want exactly once", name, len(got), got)
			}
		}
		if r.Header.Get("Sec-WebSocket-Version") != "13" || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			t.Errorf("handshake headers were altered: %v", r.Header)
		}
		if r.Header.Get("Sec-WebSocket-Key") == "caller-key" {
			t.Error("caller Sec-WebSocket-Key replaced the generated one")
		}
		for _, name := range []string{"Sec-WebSocket-Extensions", "Sec-WebSocket-Protocol"} {
			if v := r.Header.Values(name); len(v) != 0 {
				t.Errorf("caller %s reached the server: %q", name, v)
			}
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("ordinary caller header dropped: %q", r.Header.Get("Authorization"))
		}
	}, func(key string) string {
		return "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
			acceptFor(key) + "\r\n\r\n"
	})
	h := http.Header{}
	h.Set("Authorization", "Bearer tok")
	h.Set("Host", "evil.example")
	h.Set("Upgrade", "h2c")
	h.Set("Connection", "close")
	h.Set("Sec-WebSocket-Key", "caller-key")
	h.Set("Sec-WebSocket-Version", "8")
	h.Set("Sec-WebSocket-Extensions", "permessage-deflate")
	h.Set("Sec-WebSocket-Protocol", "chat")
	c, err := Dial(context.Background(), Options{URL: url + "/events", Header: h,
		AllowLoopbackHTTP: true, HandshakeTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	_ = c.Close()
	<-inspected
}

func TestUpgradeResponseMissingUpgradeOrConnectionIsRefused(t *testing.T) {
	cases := map[string]string{
		"no Upgrade":          "Connection: Upgrade\r\n",
		"wrong Upgrade":       "Upgrade: h2c\r\nConnection: Upgrade\r\n",
		"no Connection":       "Upgrade: websocket\r\n",
		"Connection no token": "Upgrade: websocket\r\nConnection: keep-alive\r\n",
	}
	for name, headers := range cases {
		t.Run(name, func(t *testing.T) {
			url := rawUpgradeServer(t, nil, func(key string) string {
				return "HTTP/1.1 101 Switching Protocols\r\n" + headers + "Sec-WebSocket-Accept: " + acceptFor(key) + "\r\n\r\n"
			})
			c, err := Dial(context.Background(), Options{URL: url, AllowLoopbackHTTP: true, HandshakeTimeout: 3 * time.Second})
			if err == nil {
				_ = c.Close()
				t.Fatal("Dial accepted a 101 without a websocket Upgrade/Connection pair")
			}
			if !errors.Is(err, ErrProtocol) {
				t.Fatalf("want ErrProtocol, got %v", err)
			}
		})
	}
}

func TestMalformedUpgradeResponseIsAnError(t *testing.T) {
	url := rawUpgradeServer(t, nil, func(string) string { return "not an http response\r\n\r\n" })
	c, err := Dial(context.Background(), Options{URL: url, AllowLoopbackHTTP: true, HandshakeTimeout: 3 * time.Second})
	if err == nil {
		_ = c.Close()
		t.Fatal("Dial accepted a malformed upgrade response")
	}
}
