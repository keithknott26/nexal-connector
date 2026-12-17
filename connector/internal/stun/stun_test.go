package stun

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// EVERY TEST IN THIS FILE IS OFFLINE. The only socket any of them opens is a
// loopback UDP listener in this process (TestObserveAgainstLoopbackResponder);
// nothing resolves or contacts a real STUN server, because a test that needs
// stun.cloudflare.com is a test that fails in CI with no network and teaches us
// nothing about the parser.

// fakeExchanger answers from a table. It records the local "socket" identity by
// counting how many times it was constructed, which is how
// TestObserveUsesOneSocket asserts the single-socket property.
type fakeExchanger struct {
	respond func(server string, request []byte) ([]byte, error)
	closed  bool
	calls   []string
}

func (f *fakeExchanger) Exchange(ctx context.Context, server string, request []byte) ([]byte, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("exchange must be deadline bounded")
	}
	f.calls = append(f.calls, server)
	return f.respond(server, request)
}

func (f *fakeExchanger) Close() error { f.closed = true; return nil }

func respondWith(addrs map[string]netip.AddrPort, xor bool) func(string, []byte) ([]byte, error) {
	return func(server string, request []byte) ([]byte, error) {
		txid, ok := RequestTransactionID(request)
		if !ok {
			return nil, errors.New("not a binding request")
		}
		addr, known := addrs[server]
		if !known {
			return nil, errors.New("no such server")
		}
		return EncodeBindingSuccess(txid, addr, xor), nil
	}
}

func TestBindingRequestShape(t *testing.T) {
	msg, txid, err := NewBindingRequest()
	if err != nil {
		t.Fatal(err)
	}
	if len(msg) != headerBytes {
		t.Fatalf("request is %d bytes, want %d", len(msg), headerBytes)
	}
	if binary.BigEndian.Uint16(msg[0:2]) != bindingRequest {
		t.Fatal("wrong message type")
	}
	if binary.BigEndian.Uint16(msg[2:4]) != 0 {
		t.Fatal("request must declare zero attribute bytes")
	}
	if binary.BigEndian.Uint32(msg[4:8]) != magicCookie {
		t.Fatal("wrong magic cookie")
	}
	// Two requests must not share a transaction id; a repeated id would make a
	// captured response replayable.
	_, second, err := NewBindingRequest()
	if err != nil {
		t.Fatal(err)
	}
	if txid == second {
		t.Fatal("transaction ids repeated")
	}
	var zero TransactionID
	if txid == zero {
		t.Fatal("transaction id is zero; it must be random")
	}
}

func TestParseXORMappedIPv4AndIPv6(t *testing.T) {
	for _, want := range []netip.AddrPort{
		netip.MustParseAddrPort("203.0.113.9:51820"),
		netip.MustParseAddrPort("[2001:db8::1]:51820"),
	} {
		_, txid, err := NewBindingRequest()
		if err != nil {
			t.Fatal(err)
		}
		got, legacy, err := Parse(EncodeBindingSuccess(txid, want, true), txid)
		if err != nil {
			t.Fatalf("%v: %v", want, err)
		}
		if got != want {
			t.Fatalf("parsed %v, want %v", got, want)
		}
		if legacy {
			t.Fatal("XOR-MAPPED-ADDRESS must not be reported as legacy")
		}
	}
}

func TestParseLegacyMappedAddressAcceptedAsFallback(t *testing.T) {
	want := netip.MustParseAddrPort("198.51.100.7:3478")
	_, txid, err := NewBindingRequest()
	if err != nil {
		t.Fatal(err)
	}
	got, legacy, err := Parse(EncodeBindingSuccess(txid, want, false), txid)
	if err != nil {
		t.Fatal(err)
	}
	if got != want || !legacy {
		t.Fatalf("got %v legacy=%v, want %v legacy=true", got, legacy, want)
	}
}

// A message carrying both forms must yield the XOR one: it is the form a NAT
// ALG cannot rewrite behind our back.
func TestXORMappedAddressWinsOverLegacy(t *testing.T) {
	_, txid, err := NewBindingRequest()
	if err != nil {
		t.Fatal(err)
	}
	legacyMsg := EncodeBindingSuccess(txid, netip.MustParseAddrPort("10.0.0.1:1"), false)
	xorMsg := EncodeBindingSuccess(txid, netip.MustParseAddrPort("203.0.113.9:443"), true)
	// Splice: header from the legacy message, both attribute blocks in the body,
	// legacy first so the parser has to prefer the later XOR attribute.
	body := append(append([]byte{}, legacyMsg[headerBytes:]...), xorMsg[headerBytes:]...)
	msg := append([]byte{}, legacyMsg[:headerBytes]...)
	binary.BigEndian.PutUint16(msg[2:4], uint16(len(body)))
	msg = append(msg, body...)
	got, legacy, err := Parse(msg, txid)
	if err != nil {
		t.Fatal(err)
	}
	if got != netip.MustParseAddrPort("203.0.113.9:443") || legacy {
		t.Fatalf("got %v legacy=%v; XOR form must win", got, legacy)
	}
}

// A legacy attribute is only a fallback, so its fault must not throw away a
// valid XOR form later in the same message -- but with no XOR form to fall
// back on, a malformed legacy attribute is still the server's final answer.
func TestMalformedLegacyAddressDoesNotDiscardXORForm(t *testing.T) {
	_, txid, err := NewBindingRequest()
	if err != nil {
		t.Fatal(err)
	}
	// MAPPED-ADDRESS 0.0.0.0:0 is refused by decodeAddress as unusable.
	legacyMsg := EncodeBindingSuccess(txid, netip.MustParseAddrPort("0.0.0.0:0"), false)
	xorMsg := EncodeBindingSuccess(txid, netip.MustParseAddrPort("203.0.113.9:443"), true)
	if _, _, err := Parse(legacyMsg, txid); !errors.Is(err, ErrMalformed) {
		t.Fatalf("legacy-only unusable address: err = %v, want ErrMalformed", err)
	}
	body := append(append([]byte{}, legacyMsg[headerBytes:]...), xorMsg[headerBytes:]...)
	msg := append([]byte{}, legacyMsg[:headerBytes]...)
	binary.BigEndian.PutUint16(msg[2:4], uint16(len(body)))
	msg = append(msg, body...)
	got, legacy, err := Parse(msg, txid)
	if err != nil {
		t.Fatalf("Parse: %v; a malformed legacy attribute discarded the XOR form", err)
	}
	if got != netip.MustParseAddrPort("203.0.113.9:443") || legacy {
		t.Fatalf("got %v legacy=%v; want the XOR form", got, legacy)
	}
	// A valid legacy attribute followed by a malformed one stays refused, as
	// before: the message does not agree with itself.
	good := EncodeBindingSuccess(txid, netip.MustParseAddrPort("198.51.100.7:3478"), false)
	body = append(append([]byte{}, good[headerBytes:]...), legacyMsg[headerBytes:]...)
	msg = append([]byte{}, good[:headerBytes]...)
	binary.BigEndian.PutUint16(msg[2:4], uint16(len(body)))
	msg = append(msg, body...)
	if _, _, err := Parse(msg, txid); !errors.Is(err, ErrMalformed) {
		t.Fatalf("valid then malformed legacy: err = %v, want ErrMalformed", err)
	}
}

// The single most important test in this package: a reply that does not carry
// our transaction id must never produce an address, however well-formed it is.
func TestWrongTransactionIDIsNeverTrusted(t *testing.T) {
	_, mine, err := NewBindingRequest()
	if err != nil {
		t.Fatal(err)
	}
	_, theirs, err := NewBindingRequest()
	if err != nil {
		t.Fatal(err)
	}
	spoof := EncodeBindingSuccess(theirs, netip.MustParseAddrPort("192.0.2.66:1234"), true)
	got, _, err := Parse(spoof, mine)
	if !errors.Is(err, ErrNoMatch) {
		t.Fatalf("err = %v, want ErrNoMatch", err)
	}
	if got.IsValid() {
		t.Fatal("an unmatched response must yield no address")
	}
}

func TestParseRejectsMalformed(t *testing.T) {
	_, txid, err := NewBindingRequest()
	if err != nil {
		t.Fatal(err)
	}
	good := EncodeBindingSuccess(txid, netip.MustParseAddrPort("203.0.113.9:4242"), true)
	mutate := func(fn func([]byte) []byte) []byte { return fn(append([]byte{}, good...)) }

	cases := []struct {
		name string
		msg  []byte
		want error
	}{
		{"empty", nil, ErrMalformed},
		{"header only truncated", good[:headerBytes-1], ErrMalformed},
		{"body truncated but header claims full length", good[:len(good)-4], ErrMalformed},
		{"oversized", make([]byte, maxMessageBytes+1), ErrMalformed},
		{"wrong cookie", mutate(func(b []byte) []byte {
			binary.BigEndian.PutUint32(b[4:8], 0xdeadbeef)
			return b
		}), ErrMalformed},
		{"leading bits set (not stun)", mutate(func(b []byte) []byte {
			binary.BigEndian.PutUint16(b[0:2], 0xC101)
			return b
		}), ErrMalformed},
		{"unaligned length", mutate(func(b []byte) []byte {
			binary.BigEndian.PutUint16(b[2:4], 6)
			return b
		}), ErrMalformed},
		{"attribute length overruns body", mutate(func(b []byte) []byte {
			binary.BigEndian.PutUint16(b[headerBytes+2:headerBytes+4], 0xffff)
			return b
		}), ErrMalformed},
		{"unknown address family", mutate(func(b []byte) []byte {
			b[headerBytes+5] = 0x09
			return b
		}), ErrMalformed},
		{"truncated ipv4 value", func() []byte {
			attr := binary.BigEndian.AppendUint16(nil, attrXORMappedAddress)
			attr = binary.BigEndian.AppendUint16(attr, 4)
			attr = append(attr, 0, familyIPv4, 0x11, 0x22) // family + port, no address
			msg := binary.BigEndian.AppendUint16(nil, bindingSuccess)
			msg = binary.BigEndian.AppendUint16(msg, uint16(len(attr)))
			msg = binary.BigEndian.AppendUint32(msg, magicCookie)
			msg = append(msg, txid[:]...)
			return append(msg, attr...)
		}(), ErrMalformed},
		{"error response", func() []byte {
			b := append([]byte{}, good...)
			binary.BigEndian.PutUint16(b[0:2], bindingErrorResponse)
			return b
		}(), ErrServerError},
		{"success with no address attribute", func() []byte {
			msg := binary.BigEndian.AppendUint16(nil, bindingSuccess)
			msg = binary.BigEndian.AppendUint16(msg, 0)
			msg = binary.BigEndian.AppendUint32(msg, magicCookie)
			return append(msg, txid[:]...)
		}(), ErrNoAddress},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			addr, _, err := Parse(c.msg, txid)
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if addr.IsValid() {
				t.Fatal("a rejected message must yield no address")
			}
		})
	}
}

// Unknown comprehension-optional attributes must be skipped, and ALTERNATE-SERVER
// must be ignored rather than followed.
func TestUnknownAndAlternateServerAttributesAreSkipped(t *testing.T) {
	want := netip.MustParseAddrPort("203.0.113.9:9999")
	_, txid, err := NewBindingRequest()
	if err != nil {
		t.Fatal(err)
	}
	unknown := binary.BigEndian.AppendUint16(nil, 0x8022) // SOFTWARE
	unknown = binary.BigEndian.AppendUint16(unknown, 5)
	unknown = append(unknown, 'a', 'b', 'c', 'd', 'e', 0, 0, 0) // padded to 8

	alternate := binary.BigEndian.AppendUint16(nil, attrAlternateServer)
	alternate = binary.BigEndian.AppendUint16(alternate, 8)
	alternate = append(alternate, 0, familyIPv4, 0x0d, 0x96, 192, 0, 2, 1)

	xorAttr := EncodeBindingSuccess(txid, want, true)[headerBytes:]
	body := append(append(append([]byte{}, unknown...), alternate...), xorAttr...)
	msg := binary.BigEndian.AppendUint16(nil, bindingSuccess)
	msg = binary.BigEndian.AppendUint16(msg, uint16(len(body)))
	msg = binary.BigEndian.AppendUint32(msg, magicCookie)
	msg = append(msg, txid[:]...)
	msg = append(msg, body...)

	got, _, err := Parse(msg, txid)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("got %v, want %v; the address attribute must survive unknown ones", got, want)
	}
}

func TestClassificationIsTriState(t *testing.T) {
	a := netip.MustParseAddrPort("203.0.113.9:1111")
	b := netip.MustParseAddrPort("203.0.113.9:2222")
	v6 := netip.MustParseAddrPort("[2001:db8::9]:1111")
	v6b := netip.MustParseAddrPort("[2001:db8::9]:2222")
	mapped := netip.MustParseAddrPort("[::ffff:203.0.113.9]:1111")
	cases := []struct {
		name string
		seen []netip.AddrPort
		want Mapping
	}{
		{"no samples", nil, MappingUnknown},
		{"one sample is never a classification", []netip.AddrPort{a}, MappingUnknown},
		{"same address from two servers", []netip.AddrPort{a, a}, MappingEndpointIndependent},
		{"different port per destination", []netip.AddrPort{a, b}, MappingEndpointDependent},
		// One server reached over IPv4 and the other over IPv6 always report
		// different addresses; that is two single samples, not a symmetric NAT.
		{"one sample per IP version is not a comparison", []netip.AddrPort{a, v6}, MappingUnknown},
		{"agreement within IPv4 beside a lone IPv6 sample", []netip.AddrPort{a, v6, a}, MappingEndpointIndependent},
		{"disagreement within IPv4 beside a lone IPv6 sample", []netip.AddrPort{v6, a, b}, MappingEndpointDependent},
		{"disagreement within IPv6 outweighs IPv4 agreement", []netip.AddrPort{a, a, v6, v6b}, MappingEndpointDependent},
		{"IPv4-mapped IPv6 form is the same IPv4 mapping", []netip.AddrPort{a, mapped}, MappingEndpointIndependent},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := classify(c.seen); got != c.want {
				t.Fatalf("classify = %v, want %v", got, c.want)
			}
		})
	}
	// The honesty requirement, asserted rather than commented: nothing in this
	// package may state that hole punching WILL work.
	for _, m := range []Mapping{MappingUnknown, MappingEndpointIndependent, MappingEndpointDependent} {
		if strings.Contains(m.Summary(), "will work") {
			t.Fatalf("%v summary promises a working hole punch: %q", m, m.Summary())
		}
	}
}

func TestObserveEndpointIndependent(t *testing.T) {
	addr := netip.MustParseAddrPort("203.0.113.9:40000")
	fake := &fakeExchanger{respond: respondWith(map[string]netip.AddrPort{
		"a.example:3478": addr, "b.example:3478": addr}, true)}
	c := &Client{Servers: []string{"a.example:3478", "b.example:3478"},
		NewExchanger: func() (Exchanger, error) { return fake, nil }}
	result, err := c.Observe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result.Reachable || result.Reflexive != addr {
		t.Fatalf("result = %+v", result)
	}
	if result.Mapping != MappingEndpointIndependent || result.MappingLabel != "endpoint-independent" {
		t.Fatalf("mapping = %v/%q", result.Mapping, result.MappingLabel)
	}
	if !fake.closed {
		t.Fatal("exchanger must be closed")
	}
}

func TestObserveEndpointDependent(t *testing.T) {
	fake := &fakeExchanger{respond: respondWith(map[string]netip.AddrPort{
		"a.example:3478": netip.MustParseAddrPort("203.0.113.9:1000"),
		"b.example:3478": netip.MustParseAddrPort("203.0.113.9:2000")}, true)}
	c := &Client{Servers: []string{"a.example:3478", "b.example:3478"},
		NewExchanger: func() (Exchanger, error) { return fake, nil }}
	result, err := c.Observe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Mapping != MappingEndpointDependent {
		t.Fatalf("mapping = %v, want endpoint-dependent", result.Mapping)
	}
	if !strings.Contains(result.Summary, "relay") {
		t.Fatalf("summary should say a relay would be needed: %q", result.Summary)
	}
}

// One server answering is NOT a classification, and one server failing is not an
// error: an unreachable STUN path is a legitimate, reportable observation.
// A repeated server is ONE destination, so it must not be able to manufacture an
// "endpoint-independent" verdict. Two samples from one server agree on every
// NAT, symmetric ones included, which is exactly the false positive this
// package says it must never produce: the mapping stays unknown and the server
// is queried once.
func TestObserveTreatsRepeatedServerAsOneDestination(t *testing.T) {
	addr := netip.MustParseAddrPort("203.0.113.9:40000")
	fake := &fakeExchanger{respond: respondWith(map[string]netip.AddrPort{"a.example:3478": addr}, true)}
	c := &Client{Servers: []string{"a.example:3478", "a.example:3478"},
		NewExchanger: func() (Exchanger, error) { return fake, nil }}
	result, err := c.Observe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result.Reachable || result.Reflexive != addr {
		t.Fatalf("the reachability half of the report must survive: %+v", result)
	}
	if result.Mapping != MappingUnknown || result.MappingLabel != "unknown" {
		t.Fatalf("mapping = %v/%q, want unknown: one destination is not a comparison",
			result.Mapping, result.MappingLabel)
	}
	if len(result.Observations) != 1 || result.Observations[0].Server != "a.example:3478" {
		t.Fatalf("a repeat must be reported once, not twice: %+v", result.Observations)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("exchanges = %v, want one: a repeat must not cost a second query", fake.calls)
	}
}

func TestObserveSingleAnswerStaysUnknownAndFailureIsNotAnError(t *testing.T) {
	fake := &fakeExchanger{respond: respondWith(map[string]netip.AddrPort{
		"a.example:3478": netip.MustParseAddrPort("203.0.113.9:1000")}, true)}
	c := &Client{Servers: []string{"a.example:3478", "down.example:3478"},
		NewExchanger: func() (Exchanger, error) { return fake, nil }}
	result, err := c.Observe(context.Background())
	if err != nil {
		t.Fatalf("a failed server must not fail Observe: %v", err)
	}
	if !result.Reachable || result.Mapping != MappingUnknown {
		t.Fatalf("result = %+v, want reachable with unknown mapping", result)
	}
	if result.Observations[1].Error == "" {
		t.Fatal("the failed server must carry a reason")
	}
}

func TestObserveAllServersUnreachable(t *testing.T) {
	fake := &fakeExchanger{respond: func(string, []byte) ([]byte, error) {
		return nil, errors.New("udp blocked")
	}}
	c := &Client{Servers: []string{"a.example:3478", "b.example:3478"},
		NewExchanger: func() (Exchanger, error) { return fake, nil }}
	result, err := c.Observe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Reachable || result.Reflexive.IsValid() || result.Mapping != MappingUnknown {
		t.Fatalf("result = %+v, want unreachable/unknown", result)
	}
}

// Spoofed datagrams on the socket must be skipped, counted and not believed,
// while the genuine reply that follows is still accepted.
func TestObserveSkipsSpoofedResponses(t *testing.T) {
	_, other, err := NewBindingRequest()
	if err != nil {
		t.Fatal(err)
	}
	want := netip.MustParseAddrPort("203.0.113.9:7000")
	attempts := 0
	fake := &fakeExchanger{respond: func(server string, request []byte) ([]byte, error) {
		attempts++
		if attempts == 1 {
			return EncodeBindingSuccess(other, netip.MustParseAddrPort("192.0.2.1:1"), true), nil
		}
		txid, _ := RequestTransactionID(request)
		return EncodeBindingSuccess(txid, want, true), nil
	}}
	c := &Client{Servers: []string{"a.example:3478"},
		NewExchanger: func() (Exchanger, error) { return fake, nil }}
	result, err := c.Observe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Reflexive != want {
		t.Fatalf("reflexive = %v, want %v", result.Reflexive, want)
	}
	if result.Observations[0].Unmatched != 1 {
		t.Fatalf("unmatched = %d, want 1", result.Observations[0].Unmatched)
	}
}

// A datagram that is not even well-formed STUN cannot carry our transaction id,
// so it is as unattributable as a spoofed reply: it is skipped and counted, and
// the genuine reply behind it is still accepted. Ending the query on it would
// report a working server as "malformed response".
func TestObserveSkipsUnattributableMalformedDatagrams(t *testing.T) {
	want := netip.MustParseAddrPort("203.0.113.9:7000")
	_, other, err := NewBindingRequest()
	if err != nil {
		t.Fatal(err)
	}
	badCookie := EncodeBindingSuccess(other, want, true)
	badCookie[4] ^= 0xFF
	junk := [][]byte{
		{0x16, 0xfe, 0xfd},        // shorter than a header
		badCookie,                 // not STUN, and not our id
		make([]byte, headerBytes), // header-sized zeros
	}
	attempts := 0
	fake := &fakeExchanger{respond: func(server string, request []byte) ([]byte, error) {
		attempts++
		if attempts <= len(junk) {
			return junk[attempts-1], nil
		}
		txid, _ := RequestTransactionID(request)
		return EncodeBindingSuccess(txid, want, true), nil
	}}
	c := &Client{Servers: []string{"a.example:3478"},
		NewExchanger: func() (Exchanger, error) { return fake, nil }}
	result, err := c.Observe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	obs := result.Observations[0]
	if obs.Error != "" || result.Reflexive != want {
		t.Fatalf("observation = %+v, want %v after the junk is skipped", obs, want)
	}
	if obs.Unmatched != len(junk) {
		t.Fatalf("unmatched = %d, want %d", obs.Unmatched, len(junk))
	}
}

// A malformed reply that DOES carry our transaction id is the server's own
// answer, so it stays final: skipping it would wait out the deadline for a
// second reply the server will never send and hide the real fault.
func TestObserveKeepsMalformedReplyToOurTransactionFinal(t *testing.T) {
	fake := &fakeExchanger{respond: func(server string, request []byte) ([]byte, error) {
		txid, _ := RequestTransactionID(request)
		reply := EncodeBindingSuccess(txid, netip.MustParseAddrPort("203.0.113.9:7000"), true)
		return reply[:len(reply)-4], nil // truncated body, header still claims it all
	}}
	c := &Client{Servers: []string{"a.example:3478"},
		NewExchanger: func() (Exchanger, error) { return fake, nil }}
	result, err := c.Observe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	obs := result.Observations[0]
	if obs.Error != ErrMalformed.Error() || obs.Unmatched != 0 || len(fake.calls) != 1 {
		t.Fatalf("observation = %+v after %d exchanges, want one final ErrMalformed", obs, len(fake.calls))
	}
}

// The classification is only meaningful if both queries leave from ONE local
// port, so Observe must construct exactly one exchanger however many servers it
// queries.
func TestObserveUsesOneSocket(t *testing.T) {
	built := 0
	fake := &fakeExchanger{respond: respondWith(map[string]netip.AddrPort{
		"a.example:3478": netip.MustParseAddrPort("203.0.113.9:1"),
		"b.example:3478": netip.MustParseAddrPort("203.0.113.9:1")}, true)}
	c := &Client{Servers: []string{"a.example:3478", "b.example:3478"},
		NewExchanger: func() (Exchanger, error) { built++; return fake, nil }}
	if _, err := c.Observe(context.Background()); err != nil {
		t.Fatal(err)
	}
	if built != 1 {
		t.Fatalf("built %d exchangers, want 1 (one local port, or the mapping comparison is meaningless)", built)
	}
	if len(fake.calls) != 2 {
		t.Fatalf("queried %v, want both servers", fake.calls)
	}
}

func TestObserveRejectsBadConfiguration(t *testing.T) {
	c := &Client{Servers: []string{"missing-port"}}
	if _, err := c.Observe(context.Background()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
	many := make([]string, maxServers+1)
	for i := range many {
		many[i] = "a.example:3478"
	}
	if _, err := (&Client{Servers: many}).Observe(context.Background()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid for too many servers", err)
	}
}

func TestObserveHonoursCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	fake := &fakeExchanger{respond: respondWith(map[string]netip.AddrPort{}, true)}
	c := &Client{Servers: []string{"a.example:3478", "b.example:3478"},
		NewExchanger: func() (Exchanger, error) { return fake, nil }}
	result, err := c.Observe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.Reachable || len(result.Observations) != 1 {
		t.Fatalf("a cancelled observe must stop after the first server: %+v", result)
	}
}

// loopbackResponder starts a STUN responder in this process on a loopback port
// and returns its host:port. It answers with the sender's own address, which is
// what a STUN server does and which here is a loopback address.
func loopbackResponder(t *testing.T) string {
	t.Helper()
	server, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Skipf("loopback UDP unavailable in this sandbox: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 1500)
		for {
			n, from, err := server.ReadFromUDP(buf)
			if err != nil {
				return
			}
			txid, ok := RequestTransactionID(buf[:n])
			if !ok {
				continue
			}
			addr, _ := netip.AddrFromSlice(from.IP.To4())
			reply := EncodeBindingSuccess(txid, netip.AddrPortFrom(addr, uint16(from.Port)), true)
			if _, err := server.WriteToUDP(reply, from); err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		server.Close()
		<-done
	})
	return net.JoinHostPort("127.0.0.1", itoa(server.LocalAddr().(*net.UDPAddr).Port))
}

// The real UDP exchanger, against responders in this process on loopback. This
// is the only test that opens a socket, and it never leaves the machine.
//
// TWO responders, not one address listed twice: both queries have to leave from
// one local socket for the same reflexive port to come back from two different
// destinations, which is the single-socket property the Exchanger contract
// requires. One destination asked twice would prove nothing, which is why
// Observe now collapses a repeat into a single query.
func TestObserveAgainstLoopbackResponder(t *testing.T) {
	first, second := loopbackResponder(t), loopbackResponder(t)
	c := &Client{Servers: []string{first, second}, PerServerTimeout: 3 * time.Second}
	result, err := c.Observe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result.Reachable {
		t.Fatalf("loopback responder unreachable: %+v", result)
	}
	if !result.Reflexive.Addr().IsLoopback() {
		t.Fatalf("reflexive = %v, want a loopback address from the local responder", result.Reflexive)
	}
	if len(result.Observations) != 2 {
		t.Fatalf("two distinct responders must give two observations: %+v", result.Observations)
	}
	// Both queries left from one socket, so the same port must come back twice.
	if result.Mapping != MappingEndpointIndependent {
		t.Fatalf("mapping = %v; one socket to two responders must look endpoint-independent", result.Mapping)
	}
}

// A deadline-free context must be refused by the UDP exchanger rather than
// blocking forever on a read.
func TestUDPExchangerRequiresDeadline(t *testing.T) {
	e, err := NewUDPExchanger()
	if err != nil {
		t.Skipf("UDP socket unavailable in this sandbox: %v", err)
	}
	defer e.Close()
	request, _, err := NewBindingRequest()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Exchange(context.Background(), "127.0.0.1:3478", request); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid for an unbounded context", err)
	}
}

// A server string that is not host:port, or whose port is out of range, must
// be refused as ErrInvalid before any packet is sent. Numeric hosts keep this
// offline.
func TestUDPExchangerRejectsMalformedServer(t *testing.T) {
	e, err := NewUDPExchanger()
	if err != nil {
		t.Skipf("UDP socket unavailable in this sandbox: %v", err)
	}
	defer e.Close()
	request, _, err := NewBindingRequest()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, server := range []string{"127.0.0.1", "127.0.0.1:0", "127.0.0.1:70000", "127.0.0.1:notaport"} {
		if _, err := e.Exchange(ctx, server, request); !errors.Is(err, ErrInvalid) {
			t.Errorf("Exchange(%q) err = %v, want ErrInvalid", server, err)
		}
	}
}

func TestDefaultServersAreTwoDistinctFreeHosts(t *testing.T) {
	if len(DefaultServers) < 2 {
		t.Fatal("at least two servers are required or the mapping is always unknown")
	}
	hosts := map[string]bool{}
	for _, s := range DefaultServers {
		host, _, err := net.SplitHostPort(s)
		if err != nil {
			t.Fatalf("%q is not host:port", s)
		}
		if hosts[host] {
			t.Fatalf("%q repeats a host; two ports on one host only reveal port-dependent mapping", s)
		}
		hosts[host] = true
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

func TestMappingStringAndSummaryAreDistinctPerState(t *testing.T) {
	want := map[Mapping]string{
		MappingUnknown:             "unknown",
		MappingEndpointIndependent: "endpoint-independent",
		MappingEndpointDependent:   "endpoint-dependent",
	}
	seen := map[string]Mapping{}
	for m, s := range want {
		if got := m.String(); got != s {
			t.Fatalf("Mapping(%d).String() = %q, want %q", m, got, s)
		}
		sum := m.Summary()
		if sum == "" {
			t.Fatalf("%v has an empty summary", m)
		}
		if prev, dup := seen[sum]; dup {
			t.Fatalf("%v and %v share the summary %q", m, prev, sum)
		}
		seen[sum] = m
	}
	// An out-of-range value must degrade to the honest "unknown", never panic.
	if got := Mapping(200).String(); got != "unknown" {
		t.Fatalf("out-of-range Mapping String() = %q, want unknown", got)
	}
	if got := Mapping(200).Summary(); got != MappingUnknown.Summary() {
		t.Fatalf("out-of-range Mapping Summary() = %q, want the unknown summary", got)
	}
}

func TestRequestTransactionIDIsStrict(t *testing.T) {
	req, txid, err := NewBindingRequest()
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := RequestTransactionID(req); !ok || got != txid {
		t.Fatalf("well-formed request: got (%x, %v), want (%x, true)", got, ok, txid)
	}

	badCookie := append([]byte(nil), req...)
	badCookie[4] ^= 0xff
	notRequest := append([]byte(nil), req...)
	binary.BigEndian.PutUint16(notRequest[0:2], bindingSuccess)

	for name, msg := range map[string][]byte{
		"nil":           nil,
		"short":         req[:headerBytes-1],
		"bad cookie":    badCookie,
		"not a request": notRequest,
	} {
		if _, ok := RequestTransactionID(msg); ok {
			t.Errorf("%s: accepted, want rejected", name)
		}
	}
}

func TestDecodeAddressDirect(t *testing.T) {
	var txid TransactionID
	for i := range txid {
		txid[i] = byte(i + 1)
	}
	cookie := uint32(magicCookie)

	// Legacy form: port and address are verbatim.
	legacy := []byte{0, familyIPv4, 0x1F, 0x90, 192, 0, 2, 7}
	got, err := decodeAddress(legacy, txid, false)
	if err != nil || got != netip.MustParseAddrPort("192.0.2.7:8080") {
		t.Fatalf("legacy decode = %v, %v", got, err)
	}

	// XOR form: the same address, masked with the cookie.
	xor := []byte{0, familyIPv4, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint16(xor[2:4], 8080^uint16(cookie>>16))
	for i, b := range []byte{192, 0, 2, 7} {
		xor[4+i] = b ^ byte(cookie>>(24-8*uint(i)))
	}
	got, err = decodeAddress(xor, txid, true)
	if err != nil || got != netip.MustParseAddrPort("192.0.2.7:8080") {
		t.Fatalf("xor decode = %v, %v", got, err)
	}

	for name, value := range map[string][]byte{
		"too short":       {0, familyIPv4, 0},
		"ipv4 wrong size": {0, familyIPv4, 0, 1, 1, 2, 3},
		"ipv6 wrong size": append([]byte{0, familyIPv6, 0, 1}, make([]byte, 4)...),
		"unknown family":  {0, 0x09, 0, 1, 1, 2, 3, 4},
	} {
		if _, err := decodeAddress(value, txid, true); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: err = %v, want ErrMalformed", name, err)
		}
	}
}

// An oversized datagram from the target is refused rather than truncated.
func TestUDPExchangerBoundsReplySize(t *testing.T) {
	e, err := NewUDPExchanger()
	if err != nil {
		t.Skipf("UDP socket unavailable in this sandbox: %v", err)
	}
	defer e.Close()
	server, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Skipf("loopback UDP unavailable: %v", err)
	}
	defer server.Close()
	go func() {
		buf := make([]byte, 64)
		_, from, err := server.ReadFromUDP(buf)
		if err != nil {
			return
		}
		server.WriteToUDP(make([]byte, maxMessageBytes+1), from)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := e.Exchange(ctx, server.LocalAddr().String(), []byte{1, 2, 3}); !errors.Is(err, ErrResponseSize) {
		t.Fatalf("err = %v, want ErrResponseSize", err)
	}
}

func TestObservePropagatesExchangerConstructionFailure(t *testing.T) {
	boom := errors.New("bind failed")
	c := &Client{Servers: []string{"a.example:3478"},
		NewExchanger: func() (Exchanger, error) { return nil, boom }}
	if _, err := c.Observe(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the constructor error", err)
	}
}

// A flood of datagrams that never carry our transaction id must end the query
// after maxDatagramsPerExchange attempts rather than hold the goroutine, and the
// observation must record ErrNoMatch plus the unmatched count.
func TestObserveGivesUpAfterBoundedUnmatchedDatagrams(t *testing.T) {
	_, other, err := NewBindingRequest()
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeExchanger{respond: func(string, []byte) ([]byte, error) {
		return EncodeBindingSuccess(other, netip.MustParseAddrPort("192.0.2.1:1"), true), nil
	}}
	c := &Client{Servers: []string{"a.example:3478"},
		NewExchanger: func() (Exchanger, error) { return fake, nil }}
	result, err := c.Observe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Reachable {
		t.Fatal("spoofed-only replies must not count as reachable")
	}
	obs := result.Observations[0]
	if obs.Unmatched != maxDatagramsPerExchange || obs.Error != ErrNoMatch.Error() {
		t.Fatalf("observation = %+v, want %d unmatched and ErrNoMatch", obs, maxDatagramsPerExchange)
	}
	if len(fake.calls) != maxDatagramsPerExchange {
		t.Fatalf("exchanges = %d, want %d", len(fake.calls), maxDatagramsPerExchange)
	}
}

// A cancelled context makes name resolution fail locally (no network is
// touched), and that failure is reported as a resolve error, not ErrInvalid.
func TestUDPExchangerReportsResolveFailure(t *testing.T) {
	e, err := NewUDPExchanger()
	if err != nil {
		t.Skipf("UDP socket unavailable in this sandbox: %v", err)
	}
	defer e.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = e.Exchange(ctx, "stun.invalid:3478", []byte{0})
	if err == nil || !strings.Contains(err.Error(), "cannot resolve server") {
		t.Errorf("Exchange err = %v, want a 'cannot resolve server' error", err)
	}
}

// Datagrams whose source IP differs from the queried server are skipped, and
// after the bounded number of strangers the exchange gives up with ErrNoMatch.
func TestUDPExchangerIgnoresDatagramsFromOtherSources(t *testing.T) {
	target, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Skipf("UDP loopback unavailable: %v", err)
	}
	defer target.Close()
	stranger, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 2)})
	if err != nil {
		t.Skipf("cannot bind 127.0.0.2 in this sandbox: %v", err)
	}
	defer stranger.Close()

	e, err := NewUDPExchanger()
	if err != nil {
		t.Skipf("UDP socket unavailable in this sandbox: %v", err)
	}
	defer e.Close()

	go func() {
		buf := make([]byte, maxMessageBytes)
		_, from, err := target.ReadFromUDP(buf)
		if err != nil {
			return
		}
		for i := 0; i < maxDatagramsPerExchange; i++ {
			_, _ = stranger.WriteToUDP([]byte("not-stun"), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: from.Port})
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	server := target.LocalAddr().String()
	if _, err := e.Exchange(ctx, server, []byte{0}); !errors.Is(err, ErrNoMatch) {
		t.Errorf("Exchange err = %v, want ErrNoMatch", err)
	}
}

// A datagram from the server's host but another port is not the server's reply
// either: it is skipped inside one exchange (no request is re-sent) and the
// genuine reply from the queried port that follows it is returned.
func TestUDPExchangerIgnoresDatagramsFromOtherPortsOnServerHost(t *testing.T) {
	target, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Skipf("UDP loopback unavailable: %v", err)
	}
	defer target.Close()
	sibling, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Skipf("UDP loopback unavailable: %v", err)
	}
	defer sibling.Close()

	e, err := NewUDPExchanger()
	if err != nil {
		t.Skipf("UDP socket unavailable in this sandbox: %v", err)
	}
	defer e.Close()

	requests := make(chan int, 1)
	go func() {
		buf := make([]byte, maxMessageBytes)
		_, from, err := target.ReadFromUDP(buf)
		if err != nil {
			return
		}
		_, _ = sibling.WriteToUDP([]byte("from-sibling-port"), from)
		// Give the stray a head start so it is queued ahead of the real reply.
		time.Sleep(50 * time.Millisecond)
		_, _ = target.WriteToUDP([]byte("from-target"), from)
		// Count any further request: a re-send would show up here.
		n := 1
		_ = target.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		for {
			if _, _, err := target.ReadFromUDP(buf); err != nil {
				break
			}
			n++
		}
		requests <- n
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	got, err := e.Exchange(ctx, target.LocalAddr().String(), []byte{0})
	if err != nil {
		t.Fatalf("Exchange err = %v, want the target's reply", err)
	}
	if string(got) != "from-target" {
		t.Fatalf("Exchange returned %q, want the reply from the queried port", got)
	}
	if n := <-requests; n != 1 {
		t.Fatalf("server saw %d requests, want 1", n)
	}
}

func TestRequestTransactionIDRejectsNonRequests(t *testing.T) {
	req, txid, err := NewBindingRequest()
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := RequestTransactionID(req); !ok || got != txid {
		t.Fatalf("valid request: got (%x, %v), want (%x, true)", got, ok, txid)
	}

	badCookie := append([]byte(nil), req...)
	badCookie[4] ^= 0xff
	wrongType := append([]byte(nil), req...)
	binary.BigEndian.PutUint16(wrongType[0:2], 0x0101) // binding success response
	for name, msg := range map[string][]byte{
		"nil":           nil,
		"short":         req[:headerBytes-1],
		"bad cookie":    badCookie,
		"not a request": wrongType,
	} {
		if _, ok := RequestTransactionID(msg); ok {
			t.Errorf("%s: accepted as a STUN request", name)
		}
	}
}

// A reply naming no usable reflexive address is malformed in both encodings,
// so a broken server cannot make the host look reachable at 0.0.0.0, and two
// such servers cannot agree their way into "endpoint-independent".
func TestParseRejectsUnusableReflexiveAddress(t *testing.T) {
	_, txid, err := NewBindingRequest()
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"0.0.0.0:4242",
		"[::]:4242",
		"[::ffff:0.0.0.0]:4242",
		"224.0.0.1:4242",
		"[ff02::1]:4242",
		"203.0.113.9:0",
	} {
		for _, xor := range []bool{true, false} {
			msg := EncodeBindingSuccess(txid, netip.MustParseAddrPort(bad), xor)
			if got, _, err := Parse(msg, txid); !errors.Is(err, ErrMalformed) {
				t.Errorf("%s (xor=%v): Parse = %v, %v; want ErrMalformed", bad, xor, got, err)
			}
		}
	}

	c := &Client{
		Servers: []string{"a.example:3478", "b.example:3478"},
		NewExchanger: func() (Exchanger, error) {
			return &fakeExchanger{respond: respondWith(map[string]netip.AddrPort{
				"a.example:3478": netip.MustParseAddrPort("0.0.0.0:4242"),
				"b.example:3478": netip.MustParseAddrPort("0.0.0.0:4242"),
			}, true)}, nil
		},
	}
	res, err := c.Observe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Reachable || res.Mapping != MappingUnknown {
		t.Fatalf("zero-address answers: Reachable=%v Mapping=%v, want false/unknown", res.Reachable, res.Mapping)
	}
}
