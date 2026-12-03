package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"nexal/connector/internal/sandbox"
)

func TestSandboxImagesWithoutRunnerOmitsQuery(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Method + " " + r.URL.RequestURI()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"images":[]}`))
	}))
	defer srv.Close()
	c, err := New(srv.URL, "tok", true)
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.SandboxImages(context.Background(), "h1", "")
	if err != nil {
		t.Fatal(err)
	}
	if got != "GET /api/v2/hosts/h1/sandbox-images" {
		t.Fatalf("route %q", got)
	}
	if string(out) != `{"images":[]}` {
		t.Fatalf("body %q", out)
	}
}

func TestReportSandboxStateRejectsBadIDAndDoesNotRetryNon400(t *testing.T) {
	var hits int
	status := http.StatusInternalServerError
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Error(w, `{"error":"boom"}`, status)
	}))
	defer srv.Close()
	c, err := New(srv.URL, "tok", true)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := c.ReportSandboxState(ctx, "h1", sandbox.StateReport{SandboxID: "../x"}); err == nil {
		t.Error("bad sandbox id accepted")
	}
	if err := c.ReportSandboxState(ctx, "bad host", sandbox.StateReport{SandboxID: "sb1"}); err == nil {
		t.Error("bad host id accepted")
	}
	if hits != 0 {
		t.Fatalf("%d requests reached the server", hits)
	}
	rep := sandbox.StateReport{SandboxID: "sb1", State: sandbox.StateRunning, LanIP: "192.168.1.2"}
	if err := c.ReportSandboxState(ctx, "h1", rep); err == nil {
		t.Error("server 500 was swallowed")
	}
	if hits != 1 {
		t.Fatalf("a 500 must not trigger the lanIp fallback; hits=%d", hits)
	}
}

func TestReportSandboxHostingStateRejectsBadHostID(t *testing.T) {
	c, err := New("http://127.0.0.1:1", "tok", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ReportSandboxHostingState(context.Background(), "bad host", true, false); err == nil {
		t.Fatal("bad host id accepted")
	}
}
