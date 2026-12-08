package agent

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func localAPIDo(t *testing.T, h http.Handler, method, path, body, auth string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "http://127.0.0.1:8788"+path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:12345"
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestLocalAPIShareWhileActiveRoutesToggleSetting(t *testing.T) {
	a, _ := testAgent(t)
	token := strings.Repeat("x", 64)
	h, err := a.Handler(token)
	if err != nil {
		t.Fatal(err)
	}
	auth := "Bearer " + token
	if w := localAPIDo(t, h, "POST", "/v1/share-while-active-on", "", auth); w.Code != http.StatusOK || !a.cfg.ShareWhileActive {
		t.Fatalf("on: got %d, enabled=%v", w.Code, a.cfg.ShareWhileActive)
	}
	if w := localAPIDo(t, h, "POST", "/v1/share-while-active-off", "{}", auth); w.Code != http.StatusOK || a.cfg.ShareWhileActive {
		t.Fatalf("off: got %d, enabled=%v", w.Code, a.cfg.ShareWhileActive)
	}
}

func TestLocalAPICommandBodyAuthAndPeersRead(t *testing.T) {
	a, _ := testAgent(t)
	token := strings.Repeat("x", 64)
	h, err := a.Handler(token)
	if err != nil {
		t.Fatal(err)
	}
	auth := "Bearer " + token
	cases := []struct {
		name, method, path, body, auth string
		code                           int
		errCode                        string
	}{
		{"missing authorization", "GET", "/v1/status", "", "", 401, "unauthorized"},
		{"wrong token", "GET", "/v1/status", "", "Bearer " + strings.Repeat("y", 64), 401, "unauthorized"},
		{"command with parameters", "POST", "/v1/pause", `{"a":1}`, auth, 400, "invalid_command_body"},
		{"oversize command body", "POST", "/v1/pause", strings.Repeat(" ", 5000), auth, 413, "body_too_large"},
		{"unauthenticated pause does not run", "POST", "/v1/pause", "", "", 401, "unauthorized"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := localAPIDo(t, h, c.method, c.path, c.body, c.auth)
			if w.Code != c.code || !strings.Contains(w.Body.String(), `"code":"`+c.errCode+`"`) {
				t.Fatalf("got %d %s, want %d %s", w.Code, w.Body.String(), c.code, c.errCode)
			}
		})
	}
	if a.Snapshot().Paused {
		t.Fatal("a rejected pause must not pause the agent")
	}
	if w := localAPIDo(t, h, "GET", "/v1/peers", "", auth); w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("peers: got %d cache=%q", w.Code, w.Header().Get("Cache-Control"))
	}
}

// A body that fails mid-read (a stalled client hitting the read timeout, an
// upload cut short of its Content-Length) is not an oversize body and must not
// be reported as one; an oversize body still is.
func TestLocalAPIBodyReadFailureIsNotReportedAsTooLarge(t *testing.T) {
	a, _ := testAgent(t)
	token := strings.Repeat("x", 64)
	h, err := a.Handler(token)
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path string, body io.Reader, contentType string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:8788"+path, body)
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("Authorization", "Bearer "+token)
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	cases := []struct {
		name, method, path, contentType string
		body                            io.Reader
		code                            int
		errCode                         string
	}{
		{"command cut short", "POST", "/v1/pause", "", io.MultiReader(strings.NewReader("{"), iotestErrReader{}), 400, "body_read_failed"},
		{"policy cut short", "PUT", "/v1/policy", "application/json", io.MultiReader(strings.NewReader("{"), iotestErrReader{}), 400, "body_read_failed"},
		{"oversize command", "POST", "/v1/pause", "", strings.NewReader(strings.Repeat(" ", 5000)), 413, "body_too_large"},
		{"oversize policy", "PUT", "/v1/policy", "application/json", strings.NewReader(strings.Repeat(" ", 5000)), 413, "body_too_large"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := do(c.method, c.path, c.body, c.contentType)
			if w.Code != c.code || !strings.Contains(w.Body.String(), `"code":"`+c.errCode+`"`) {
				t.Fatalf("got %d %s, want %d %s", w.Code, w.Body.String(), c.code, c.errCode)
			}
		})
	}
	if a.Snapshot().Paused {
		t.Fatal("a pause whose body could not be read must not pause the agent")
	}
}

type iotestErrReader struct{}

func (iotestErrReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
