// Package client implements the contract's host-scoped REST prototype.
package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"nexal/connector/internal/config"
	"nexal/connector/internal/observability"
	"nexal/connector/internal/remoteinference"
)

type Attempt struct {
	Execution      string    `json:"execution,omitempty"`
	ID             string    `json:"id"`
	JobID          string    `json:"jobId"`
	HostID         string    `json:"hostId"`
	Template       string    `json:"template"`
	Samples        int64     `json:"samples"`
	LeaseExpiresAt time.Time `json:"leaseExpiresAt"`
	MaxCostCents   int64     `json:"maxCostCents"`
}
type Result struct {
	Samples int64   `json:"samples"`
	Inside  int64   `json:"inside"`
	Pi      float64 `json:"pi"`
}
type PQ struct {
	Configured bool   `json:"configured"`
	Verified   bool   `json:"verified"`
	Protocol   string `json:"protocol"`
}

// InferenceStats is the throughput summary carried in a heartbeat.
type InferenceStats = remoteinference.Stats

type Heartbeat struct {
	AcceptJobsUntil      string `json:"acceptJobsUntil,omitempty"`
	OwnerActive          bool   `json:"ownerActive"`
	AvailableMemoryBytes uint64 `json:"availableMemoryBytes"`
	PQ                   PQ     `json:"pq"`
	Version              string `json:"version"`
	// TunnelStatus is embedded in the heartbeat when a tunnel report is due,
	// so the coordinator receives both in a single HTTP call. Coordinators
	// that do not support this field ignore it; the agent falls back to the
	// separate ReportTunnelStatus call when TunnelStatusAcked is false in the
	// response.
	TunnelStatus *TunnelStatusReport `json:"tunnelStatus,omitempty"`
	// Inference is this Mac's AI throughput (see remoteinference.Stats), attached only while it has something to
	// report and only to a heartbeat that is being sent anyway: no extra request. A coordinator that predates it
	// answers 400; the agent then stops sending it for an hour (agent.hostHeartbeat).
	Inference *InferenceStats `json:"inference,omitempty"`
}
type Renewal struct {
	OK              bool      `json:"ok"`
	LeaseExpiresAt  time.Time `json:"leaseExpiresAt"`
	CancelRequested bool      `json:"cancelRequested"`
}
type Enrollment struct {
	Code         string `json:"code"`
	Name         string `json:"name"`
	Platform     string `json:"platform"`
	Arch         string `json:"arch"`
	CPUCores     int    `json:"cpuCores"`
	MemoryBytes  uint64 `json:"memoryBytes"`
	StorageBytes uint64 `json:"storageBytes"`
}
type Identity struct {
	HostID string `json:"hostId"`
	Token  string `json:"token"`
}

// HeartbeatResponse carries the coordinator's response to a heartbeat,
// including an optional server-suggested polling interval.
type HeartbeatResponse struct {
	HeartbeatSeconds  int  `json:"heartbeatSeconds"`
	TunnelStatusAcked bool `json:"tunnelStatusAcked"`
}

type API interface {
	Heartbeat(context.Context, string, Heartbeat) (HeartbeatResponse, error)
	RequestBandwidthOpen(context.Context, string) error
	Next(context.Context, string) (*Attempt, error)
	SelfTest(context.Context, string) (bool, *Attempt, error)
	Renew(context.Context, string) (Renewal, error)
	Complete(context.Context, string, Result, float64) (bool, error)
}
type Client struct {
	base  string
	token string
	http  *http.Client
	// dev records that this client was built for a development profile, where the
	// coordinator may be plain-HTTP loopback. It is read only by the pairing
	// validator, to relax the https clause that would otherwise make the loopback
	// profile (and the offline test harness) unable to construct a payload at all.
	dev bool
	// logger, when set, records one Debug line per coordinator request: method,
	// path, status and duration. Never headers, bodies, query strings or origin.
	logger *slog.Logger
}

// SetLogger installs the per-request diagnostic logger. Call before the client
// is shared between goroutines.
func (c *Client) SetLogger(l *slog.Logger) { c.logger = l }

func (c *Client) logRequest(method, path string, status int, started time.Time, err error) {
	if c.logger == nil {
		return
	}
	p, _, _ := strings.Cut(path, "?")
	attrs := []any{"method", method, "path", p, "status", status, "durationMs", time.Since(started).Milliseconds()}
	if err != nil {
		attrs = append(attrs, "error", err.Error())
	}
	c.logger.Debug("coordinator request", attrs...)
}

func New(base, token string, dev bool) (*Client, error) {
	if err := config.ValidateURL(base, dev); err != nil {
		return nil, err
	}
	if len(token) > 4096 {
		return nil, errors.New("invalid host credential")
	}
	for _, r := range token {
		if r <= 32 || r > 126 {
			return nil, errors.New("invalid host credential")
		}
	}
	tr := &http.Transport{
		Proxy:       nil, // avoid ambient proxy settings forwarding host credentials
		DialContext: (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		// TLS 1.3 floor: the coordinator is our own origin, so there is no 1.2-only
		// peer to accommodate, and the hybrid ML-KEM key exchanges are 1.3-only.
		//
		// CurvePreferences is deliberately left nil, and must stay nil. Go enables
		// X25519MLKEM768 (and, from Go 1.26, the SecP hybrids) only for a nil
		// CurvePreferences; setting the field to "pin" a group disables every group
		// not listed, which is how a change meant as post-quantum hardening ends up
		// shipping a classical-only handshake. Go also ignores the list's order, so
		// listing a group first buys nothing. Leaving it nil already negotiates
		// X25519MLKEM768 against the coordinator, and keeps a working fallback if an
		// origin ever drops the group instead of failing every request.
		//
		// The GODEBUG defaults that gate these groups (tlsmlkem, tlssecpmlkem) come
		// from the go directive in go.mod, not from the installed toolchain: lowering
		// that directive below go 1.24 turns post-quantum key agreement off with no
		// code change here. TestCoordinatorHandshakeIsTLS13AndPostQuantum asserts the
		// negotiated group, so that downgrade fails the test suite instead of passing
		// silently. Certificate authentication remains classical (WebPKI, no ML-DSA).
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS13}, // gitleaks:allow -- public algorithm names in the comment above, not key material
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 8 * time.Second,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
	}
	return &Client{base: strings.TrimRight(base, "/"), token: token, dev: dev, http: &http.Client{
		Timeout: 10 * time.Second, Transport: observability.Transport{Base: tr},
		CheckRedirect: func(*http.Request, []*http.Request) error { return errRedirectForbidden },
	}}, nil
}

// StatusError is a non-2xx coordinator response. It deliberately carries the
// status code and NOTHING else: no URL, no response body, no bearer token.
//
// Code is the one exception, and it is narrow: the machine-readable
// error.code from the contract's {error:{code,message}} shape, kept only when
// it is 1–64 characters of [a-z0-9_]. It exists so a caller can tell one 409
// from another (e.g. wake's no_wake_relay) without string-matching prose.
// Message is the coordinator's own explanation of a 4xx (error.message), cleaned
// to one short printable line; Error() appends it so the owner sees why, not just a number.
type StatusError struct {
	Status  int
	Code    string
	Message string
}

// ErrorCode is the coordinator's machine-readable error code ("" when it sent none).
func (e *StatusError) ErrorCode() string { return e.Code }

func (e *StatusError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("coordinator rejected request (HTTP %d): %s", e.Status, e.Message)
	}
	return fmt.Sprintf("coordinator rejected request (HTTP %d)", e.Status)
}

func ValidID(id string) bool {
	if len(id) < 1 || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return false
		}
	}
	return true
}
func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	return c.do(ctx, method, path, in, out, true)
}

// callLenient is call without DisallowUnknownFields, for the v2 host endpoints
// added alongside live presence and Wake-on-LAN. HARDENING-PLAN §43 records why
// strict decoding of coordinator responses is a hazard: the Worker deploys
// instantly while installed connectors lag, so one new server field would break
// every installed client at once. These endpoints are new, so they start
// lenient; every field they DO read is still validated by the caller. A nil
// out accepts any bounded 2xx body and reads nothing from it.
func (c *Client) callLenient(ctx context.Context, method, path string, in, out any) error {
	return c.do(ctx, method, path, in, out, false)
}

func (c *Client) do(ctx context.Context, method, path string, in, out any, strict bool) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return errors.New("cannot encode request")
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return errors.New("cannot construct request")
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	started := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		terr := transportError(err)
		c.logRequest(method, path, 0, started, terr)
		return terr
	} // never expose URL or bearer in errors
	defer resp.Body.Close()
	c.logRequest(method, path, resp.StatusCode, started, nil)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if path == "/api/hosts/enroll" && resp.StatusCode == http.StatusConflict {
			return errors.New("coordinator rejected enrollment (HTTP 409): invitation invalid, expired, or already used; generate a fresh enr_ invitation in Hosts > Enroll host, not an owner token")
		}
		// Typed so a caller can distinguish "the feature is switched off" (503) from
		// "this host credential is not accepted" (401) without string matching, which
		// is what the pairing command needs in order to tell the owner WHICH of the
		// several possible causes applies (HARDENING-PLAN §26). The message is
		// unchanged, so existing callers and their tests see exactly what they did.
		code, msg := errorDetail(resp.Body)
		if resp.StatusCode >= 500 {
			msg = "" // a server fault may carry backend detail; only the coordinator's own 4xx answers are shown
		}
		return &StatusError{Status: resp.StatusCode, Code: code, Message: msg}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, (64<<10)+1))
	if err != nil {
		return transportError(err)
	}
	if len(b) > 64<<10 {
		return errors.New("coordinator response too large or unreadable")
	}
	if out == nil && !strict {
		return nil
	}
	if err := config.CheckJSONObject(b); err != nil {
		return errors.New("invalid coordinator response schema")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	if strict {
		d.DisallowUnknownFields()
	}
	if err = d.Decode(out); err != nil {
		return errors.New("invalid coordinator response schema")
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("trailing coordinator response")
	}
	return nil
}
func (c *Client) Enroll(ctx context.Context, e Enrollment) (Identity, error) {
	var out Identity
	err := c.call(ctx, "POST", "/api/hosts/enroll", e, &out)
	if err == nil && (!ValidID(out.HostID) || len(out.Token) < 16 || len(out.Token) > 4096 || strings.ContainsAny(out.Token, " \r\n\t")) {
		err = errors.New("invalid enrollment identity")
	}
	return out, err
}
func (c *Client) Heartbeat(ctx context.Context, host string, h Heartbeat) (HeartbeatResponse, error) {
	if !ValidID(host) {
		return HeartbeatResponse{}, errors.New("invalid host id")
	}
	var out struct {
		OK                bool `json:"ok"`
		LeaseSeconds      int  `json:"leaseSeconds"`
		HeartbeatSeconds  int  `json:"heartbeatSeconds"`
		TunnelStatusAcked bool `json:"tunnelStatusAcked"`
	}
	if err := c.call(ctx, "POST", "/api/hosts/"+url.PathEscape(host)+"/heartbeat", h, &out); err != nil {
		return HeartbeatResponse{}, err
	}
	if !out.OK {
		return HeartbeatResponse{}, errors.New("heartbeat not accepted")
	}
	return HeartbeatResponse{HeartbeatSeconds: out.HeartbeatSeconds, TunnelStatusAcked: out.TunnelStatusAcked}, nil
}
func (c *Client) Next(ctx context.Context, host string) (*Attempt, error) {
	if !ValidID(host) {
		return nil, errors.New("invalid host id")
	}
	var out struct {
		Attempt *Attempt `json:"attempt"`
	}
	err := c.call(ctx, "GET", "/api/hosts/"+url.PathEscape(host)+"/next", nil, &out)
	return out.Attempt, err
}

// SelfTest polls GET /api/hosts/:id/self-test: the owner's queued capability
// self-test for this host, if any. It is a separate, cheap poll from Next so a
// connector can check for it on a tight cadence without affecting the ordinary
// (gated) job-admission poll, and the coordinator additionally nudges this host
// over the presence socket (selftest.request) the moment one is queued.
func (c *Client) SelfTest(ctx context.Context, host string) (pending bool, attempt *Attempt, err error) {
	if !ValidID(host) {
		return false, nil, errors.New("invalid host id")
	}
	var out struct {
		Pending bool     `json:"pending"`
		Attempt *Attempt `json:"attempt"`
	}
	err = c.call(ctx, "GET", "/api/hosts/"+url.PathEscape(host)+"/self-test", nil, &out)
	return out.Pending, out.Attempt, err
}
func (c *Client) Renew(ctx context.Context, id string) (Renewal, error) {
	var out Renewal
	if !ValidID(id) {
		return out, errors.New("invalid attempt id")
	}
	err := c.call(ctx, "POST", "/api/attempts/"+url.PathEscape(id)+"/heartbeat", struct{}{}, &out)
	if err == nil && !out.OK {
		err = errors.New("lease renewal rejected")
	}
	return out, err
}
func (c *Client) Complete(ctx context.Context, id string, r Result, seconds float64) (bool, error) {
	if !ValidID(id) {
		return false, errors.New("invalid attempt id")
	}
	var out struct {
		Accepted bool `json:"accepted"`
	}
	err := c.call(ctx, "POST", "/api/attempts/"+url.PathEscape(id)+"/complete",
		struct {
			Result       Result  `json:"result"`
			UsageSeconds float64 `json:"usageSeconds"`
		}{r, seconds}, &out)
	return out.Accepted, err
}

// errorDetail reads {"error":{"code":..,"message":..}}: the code only when it is 1–64 characters of
// [a-z0-9_], the message as one printable line of at most 240 characters.
func errorDetail(r io.Reader) (string, string) {
	b, err := io.ReadAll(io.LimitReader(r, 8<<10))
	if err != nil {
		return "", ""
	}
	var shape struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(b, &shape) != nil {
		return "", ""
	}
	return cleanCode(shape.Error.Code), cleanMessage(shape.Error.Message)
}

func cleanCode(code string) string {
	if len(code) < 1 || len(code) > 64 {
		return ""
	}
	for _, r := range code {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_') {
			return ""
		}
	}
	return code
}

func cleanMessage(m string) string {
	var b strings.Builder
	for _, r := range m {
		if b.Len() >= 240 {
			break
		}
		if unicode.IsPrint(r) {
			if b.Len()+utf8.RuneLen(r) > 240 { // keep the 240-byte bound strict for multi-byte runes
				break
			}
			b.WriteRune(r)
		} else if unicode.IsSpace(r) {
			b.WriteByte(' ')
		}
	}
	return strings.TrimSpace(b.String())
}
