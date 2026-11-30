package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nexal/connector/internal/config"
)

// A "claimed" session carries no credentials, so statusPairV2 only relays the
// coordinator's state: it authenticates with the stored poll credential, prints
// enrollmentStatus, and leaves the saved config unenrolled.
func TestStatusPairV2ClaimedRelaysStateWithoutEnrolling(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"schemaVersion":2,"sessionId":"` + cancelTestSession + `","status":"claimed","step":"claimed","expiresAt":"` +
			time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano) + `"}`))
	}))
	defer srv.Close()
	path := cancelConfigWithCoordinator(t, srv.URL)
	var err error
	out := captureStdout(t, func() { err = statusPairV2(context.Background(), path, cancelTestSession) })
	if err != nil {
		t.Fatal(err)
	}
	if want := "/api/v2/enrollment-sessions/" + cancelTestSession; gotPath != want {
		t.Fatalf("path = %q, want %q", gotPath, want)
	}
	if gotAuth != "Bearer "+cancelTestToken {
		t.Fatalf("authorization = %q", gotAuth)
	}
	var got map[string]map[string]any
	if jerr := json.Unmarshal([]byte(out), &got); jerr != nil {
		t.Fatalf("bad JSON %q: %v", out, jerr)
	}
	if got["enrollmentStatus"]["status"] != "claimed" {
		t.Fatalf("output = %v", got)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Enrollment != nil || cfg.HostID != "" {
		t.Fatalf("claimed status must not enroll this Mac: %+v", cfg)
	}
}

// A joining session whose credentials are absent and that was never persisted
// locally must fail instead of starting the mesh.
func TestStatusPairV2JoiningWithoutDurableEnrollmentFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"schemaVersion":2,"sessionId":"` + cancelTestSession + `","status":"joining","step":"joining",` +
			`"accountId":"acct_1","networkId":"net_1","deviceId":"` + strings.Repeat("a", 64) + `","hostId":"host_1",` +
			`"managementUrl":"https://mesh.example.com","expiresAt":"` + time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano) + `"}`))
	}))
	defer srv.Close()
	path := cancelConfigWithCoordinator(t, srv.URL)
	var err error
	out := captureStdout(t, func() { err = statusPairV2(context.Background(), path, cancelTestSession) })
	if err == nil || !strings.Contains(err.Error(), "before durable local storage") {
		t.Fatalf("err = %v, want durable storage refusal", err)
	}
	if out != "" {
		t.Fatalf("failed status must not print output: %q", out)
	}
}
