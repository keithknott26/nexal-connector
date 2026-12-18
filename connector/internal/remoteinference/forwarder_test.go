package remoteinference

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func freeAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestForwarderSwapsServersAndSaysWhenThereIsNone(t *testing.T) {
	one := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "one "+r.URL.Path) }))
	defer one.Close()
	two := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "two") }))
	defer two.Close()
	addr := freeAddr(t)
	f, err := NewForwarder(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if code, body := get(t, "http://"+addr+"/v1/models"); code != 503 || !strings.Contains(body, "starting") {
		t.Fatal(code, body)
	}
	f.SetUpstream(strings.TrimPrefix(one.URL, "http://"), "")
	if code, body := get(t, "http://"+addr+"/v1/models"); code != 200 || body != "one /v1/models" {
		t.Fatal(code, body)
	}
	f.SetUpstream(strings.TrimPrefix(two.URL, "http://"), "")
	if _, body := get(t, "http://"+addr+"/x"); body != "two" {
		t.Fatal(body)
	}
	f.SetUpstream("", "The pool lost a member.")
	if code, body := get(t, "http://"+addr+"/x"); code != 503 || !strings.Contains(body, "lost a member") {
		t.Fatal(code, body)
	}
	if _, err := NewForwarder(addr); err == nil {
		t.Fatal("a second forwarder on the same address should fail")
	}
	// A server that went away is a clear 502, not a hang.
	f.SetUpstream(freeAddr(t), "")
	if code, body := get(t, "http://"+addr+"/x"); code != 502 || !strings.Contains(body, "stopped answering") {
		t.Fatal(code, body)
	}
	if n, quiet := f.Busy(); n != 0 || quiet > time.Minute {
		t.Fatal(n, quiet)
	}
}

func TestForwarderAlsoListensOnExtraAddresses(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") }))
	defer up.Close()
	a, b := freeAddr(t), freeAddr(t)
	f, err := NewForwarder(a, b)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.SetUpstream(strings.TrimPrefix(up.URL, "http://"), "")
	for _, addr := range []string{a, b} {
		if code, body := get(t, "http://"+addr+"/v1/models"); code != 200 || body != "ok" {
			t.Fatal(addr, code, body)
		}
	}
	if _, err := NewForwarder(freeAddr(t), a); err == nil {
		t.Fatal("an extra address that is taken should fail")
	}
}

func TestForwarderEndpointsOrder(t *testing.T) {
	f, err := NewForwarder("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.addrs = []string{"100.86.56.136:8015", "127.0.0.1:8015", "192.168.1.20:8015"}
	got := strings.Join(f.Endpoints(), " ")
	want := "http://100.86.56.136:8015/v1 http://192.168.1.20:8015/v1 http://127.0.0.1:8015/v1"
	if got != want {
		t.Fatalf("got %s", got)
	}
}

func TestForwarderSendsNoForwardedHeadersUpstream(t *testing.T) {
	var got http.Header
	var host string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, host = r.Header.Clone(), r.Host
		_, _ = io.WriteString(w, "ok "+r.URL.RequestURI())
	}))
	defer up.Close()
	addr := freeAddr(t)
	f, err := NewForwarder(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	upHost := strings.TrimPrefix(up.URL, "http://")
	f.SetUpstream(upHost, "")
	req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/v1/x?a=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	req.Header.Set("X-Forwarded-Host", "evil.example")
	req.Header.Set("X-Forwarded-Proto", "https")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(b) != "ok /v1/x?a=1" {
		t.Fatal(resp.StatusCode, string(b))
	}
	if host != upHost {
		t.Fatalf("upstream Host = %q, want %q", host, upHost)
	}
	for _, h := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
		if v := got.Get(h); v != "" {
			t.Fatalf("upstream saw %s: %q", h, v)
		}
	}
}
