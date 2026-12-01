package cybersecurity

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func validationGrant() ValidationRun {
	return ValidationRun{ID: uuid.NewString(), Nonce: uuid.NewString(), Module: "canary_integrity", ExpiresAt: time.Now().Add(time.Minute)}
}
func TestValidationBoundaries(t *testing.T) {
	for _, change := range []func(*ValidationRun){func(r *ValidationRun) { r.Module = "shell" }, func(r *ValidationRun) { r.ExpiresAt = time.Now().Add(10 * time.Minute) }, func(r *ValidationRun) { r.ID = "../../bad" }, func(r *ValidationRun) { r.Module = "network_canary"; r.TargetIP = "127.0.0.1" }} {
		r := validationGrant()
		change(&r)
		if r.Validate(time.Now()) == nil {
			t.Fatal("accepted invalid grant")
		}
	}
}
func TestValidationRealCanaryAndCleanup(t *testing.T) {
	dir := t.TempDir()
	r := validationGrant()
	calls := 0
	executed, reason, err := (Canary{Directory: dir}).ValidateLocal(context.Background(), r, func(_ context.Context, e Event) error {
		calls++
		if e.EvidenceRef != "validation_"+r.ID || e.Detector != "validation_canary_integrity" {
			t.Fatal("uncorrelated event")
		}
		return e.Validate(time.Now())
	})
	if err != nil || !executed || reason != "completed" || calls != 1 {
		t.Fatalf("%v %v %s %d", err, executed, reason, calls)
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 0 {
		t.Fatal("artifact left behind")
	}
}
func TestValidationRejectsRetiredScannerModule(t *testing.T) {
	r := validationGrant()
	r.Module = "scanner_fixture"
	executed, reason, err := (Canary{Directory: t.TempDir()}).ValidateLocal(context.Background(), r, func(context.Context, Event) error { t.Fatal("fabricated evidence"); return nil })
	if err == nil || executed || reason != "execution_failed" {
		t.Fatalf("%v %v %s", err, executed, reason)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err = (Canary{}).ValidateLocal(ctx, validationGrant(), nil); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestValidationHoneypotAuthorizationAndReplay(t *testing.T) {
	r := validationGrant()
	r.Module = "network_canary"
	r.TargetIP = "100.86.1.2"
	allowed := true
	reports := 0
	h, _ := validationHandler(context.Background(), r, func(context.Context) bool { return allowed }, func(context.Context, Event) error { reports++; return nil })
	request := func(token string) int {
		req := httptest.NewRequest("POST", "http://mesh/validation/"+r.ID, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	if request("wrong") != 404 || reports != 0 {
		t.Fatal("unauthorized report")
	}
	allowed = false
	if request(r.Nonce) != 410 || reports != 0 {
		t.Fatal("revocation ignored")
	}
	allowed = true
	if request(r.Nonce) != 204 || reports != 1 {
		t.Fatal("missing evidence")
	}
	if request(r.Nonce) != 404 || reports != 1 {
		t.Fatal("replayed exercise")
	}
}

func TestServeValidationRejectsBeforeListening(t *testing.T) {
	expired := validationGrant()
	expired.ExpiresAt = time.Now().Add(-time.Minute)
	for name, r := range map[string]ValidationRun{"local module": validationGrant(), "expired grant": expired} {
		called := false
		executed, reason, err := ServeValidation(context.Background(), r,
			func(context.Context) bool { called = true; return true },
			func(context.Context) error { called = true; return nil },
			func(context.Context, Event) error { called = true; return nil })
		if executed || reason != "execution_failed" || err == nil || called {
			t.Fatalf("%s: executed=%v reason=%q err=%v callbacks=%v", name, executed, reason, err, called)
		}
	}
}

func TestServeValidationReportsSensorUnavailableWhenMeshIPCannotBind(t *testing.T) {
	r := validationGrant()
	r.Module = "network_canary"
	// A CGNAT address that is not assigned to any local interface cannot be bound.
	r.TargetIP = "100.127.255.254"
	called := false
	executed, reason, err := ServeValidation(context.Background(), r,
		func(context.Context) bool { called = true; return true },
		func(context.Context) error { called = true; return nil },
		func(context.Context, Event) error { called = true; return nil })
	if executed || reason != "sensor_unavailable" || err == nil || called {
		t.Fatalf("executed=%v reason=%q err=%v callbacks=%v", executed, reason, err, called)
	}
}

func TestValidationHandlerRejectsMalformedRequestsAndSurfacesReportFailure(t *testing.T) {
	r := validationGrant()
	r.Module = "network_canary"
	r.TargetIP = "100.86.1.2"
	reportErr := errors.New("evidence store down")
	reports := 0
	h, result := validationHandler(context.Background(), r, func(context.Context) bool { return true }, func(context.Context, Event) error { reports++; return reportErr })
	do := func(method, path, body string) int {
		req := httptest.NewRequest(method, "http://mesh"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+r.Nonce)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	for name, code := range map[string]int{
		"wrong method": do("GET", "/validation/"+r.ID, ""),
		"wrong path":   do("POST", "/validation/"+uuid.NewString(), ""),
		"with body":    do("POST", "/validation/"+r.ID, "x"),
	} {
		if code != 404 {
			t.Fatalf("%s: code = %d, want 404", name, code)
		}
	}
	if reports != 0 {
		t.Fatalf("malformed requests reached report: %d", reports)
	}
	if code := do("POST", "/validation/"+r.ID, ""); code != 503 {
		t.Fatalf("report failure code = %d, want 503", code)
	}
	if err := <-result; !errors.Is(err, reportErr) {
		t.Fatalf("result = %v, want report error", err)
	}
	if code := do("POST", "/validation/"+r.ID, ""); code != 404 || reports != 1 {
		t.Fatalf("nonce reusable after failed report: code=%d reports=%d", code, reports)
	}
}

func TestValidateLocalRejectsNetworkModuleAndPropagatesReportFailure(t *testing.T) {
	net := validationGrant()
	net.Module = "network_canary"
	net.TargetIP = "100.86.1.2"
	executed, reason, err := (Canary{Directory: t.TempDir()}).ValidateLocal(context.Background(), net, func(context.Context, Event) error { t.Fatal("reported for a network exercise"); return nil })
	if err == nil || executed || reason != "execution_failed" {
		t.Fatalf("network module: executed=%v reason=%q err=%v", executed, reason, err)
	}

	dir := t.TempDir()
	reportErr := errors.New("evidence store down")
	executed, reason, err = (Canary{Directory: dir}).ValidateLocal(context.Background(), validationGrant(), func(context.Context, Event) error { return reportErr })
	if !errors.Is(err, reportErr) || !executed || reason != "completed" {
		t.Fatalf("report failure: executed=%v reason=%q err=%v", executed, reason, err)
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Fatal("artifact left behind after report failure")
	}

	missing := filepath.Join(t.TempDir(), "absent")
	executed, reason, err = (Canary{Directory: missing}).ValidateLocal(context.Background(), validationGrant(), func(context.Context, Event) error { return nil })
	if err == nil || executed || reason != "execution_failed" {
		t.Fatalf("missing directory: executed=%v reason=%q err=%v", executed, reason, err)
	}
}

func TestValidationHandlerRejectsWrongNonceAndCancelledContextWithoutConsumingNonce(t *testing.T) {
	r := validationGrant()
	r.Module = "network_canary"
	r.TargetIP = "100.86.1.2"
	ctx, cancel := context.WithCancel(context.Background())
	reports := 0
	h, _ := validationHandler(ctx, r, func(context.Context) bool { return true }, func(context.Context, Event) error { reports++; return nil })
	do := func(auth string) int {
		req := httptest.NewRequest("POST", "http://mesh/validation/"+r.ID, nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	for name, auth := range map[string]string{"missing header": "", "wrong nonce": "Bearer " + uuid.NewString(), "no bearer prefix": r.Nonce} {
		if code := do(auth); code != 404 {
			t.Fatalf("%s: code = %d, want 404", name, code)
		}
	}
	cancel()
	if code := do("Bearer " + r.Nonce); code != 410 {
		t.Fatalf("cancelled context code = %d, want 410", code)
	}
	if reports != 0 {
		t.Fatalf("rejected requests reached report: %d", reports)
	}
}

func TestValidateLocalPropagatesReportFailureAndCleansUp(t *testing.T) {
	dir := t.TempDir()
	reportErr := errors.New("evidence store down")
	executed, reason, err := (Canary{Directory: dir}).ValidateLocal(context.Background(), validationGrant(),
		func(context.Context, Event) error { return reportErr })
	if !errors.Is(err, reportErr) || !executed || reason != "completed" {
		t.Fatalf("executed=%v reason=%q err=%v", executed, reason, err)
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Fatalf("artifact left behind after report failure: %v", files)
	}
}

func TestValidateLocalFailsWhenWorkDirectoryIsMissing(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	executed, reason, err := (Canary{Directory: missing}).ValidateLocal(context.Background(), validationGrant(),
		func(context.Context, Event) error { t.Fatal("evidence reported without a probe"); return nil })
	if err == nil || executed || reason != "execution_failed" {
		t.Fatalf("executed=%v reason=%q err=%v", executed, reason, err)
	}
}

func TestValidationNetworkTargetAndDeadlineBoundaries(t *testing.T) {
	now := time.Now()
	net := func(ip string, ttl time.Duration) ValidationRun {
		r := validationGrant()
		r.Module, r.TargetIP, r.ExpiresAt = "network_canary", ip, now.Add(ttl)
		return r
	}
	for _, ok := range []ValidationRun{net("100.64.0.1", time.Minute), net("100.127.255.254", 125*time.Second)} {
		if err := ok.Validate(now); err != nil {
			t.Fatalf("rejected valid grant %s: %v", ok.TargetIP, err)
		}
	}
	for name, bad := range map[string]ValidationRun{
		"below CGNAT":      net("100.63.255.255", time.Minute),
		"above CGNAT":      net("100.128.0.0", time.Minute),
		"private LAN":      net("192.168.1.10", time.Minute),
		"empty target":     net("", time.Minute),
		"not an address":   net("example.com", time.Minute),
		"deadline passed":  net("100.64.0.1", 0),
		"deadline too far": net("100.64.0.1", 126*time.Second),
	} {
		if bad.Validate(now) == nil {
			t.Fatalf("%s: accepted invalid grant", name)
		}
	}
	r := validationGrant()
	r.Nonce = strings.ToUpper(r.Nonce)
	if r.Validate(time.Now()) == nil {
		t.Fatal("accepted non-canonical nonce")
	}
}

func TestValidateLocalSurfacesReportFailureAndStillCleansUp(t *testing.T) {
	dir := t.TempDir()
	reportErr := errors.New("evidence store down")
	executed, reason, err := (Canary{Directory: dir}).ValidateLocal(context.Background(), validationGrant(),
		func(context.Context, Event) error { return reportErr })
	if !executed || reason != "completed" || !errors.Is(err, reportErr) {
		t.Fatalf("executed=%v reason=%q err=%v, want executed completed with report error", executed, reason, err)
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Fatalf("artifact left behind after report failure: %d entries", len(files))
	}
}

func TestValidateLocalFailsWhenDirectoryMissing(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent")
	executed, reason, err := (Canary{Directory: missing}).ValidateLocal(context.Background(), validationGrant(),
		func(context.Context, Event) error { t.Fatal("must not report"); return nil })
	if executed || reason != "execution_failed" || err == nil {
		t.Fatalf("executed=%v reason=%q err=%v", executed, reason, err)
	}
}

func TestValidateLocalReportsCancelledForCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	executed, reason, err := Canary{Directory: t.TempDir()}.ValidateLocal(ctx, validationGrant(), func(context.Context, Event) error { called = true; return nil })
	if executed || reason != "cancelled" || !errors.Is(err, context.Canceled) || called {
		t.Fatalf("executed=%v reason=%q err=%v reported=%v", executed, reason, err, called)
	}
}

func TestValidateLocalReportsExecutionFailedWhenScratchDirectoryCannotBeCreated(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does", "not", "exist")
	called := false
	executed, reason, err := Canary{Directory: missing}.ValidateLocal(context.Background(), validationGrant(),
		func(context.Context, Event) error { called = true; return nil })
	if executed || reason != "execution_failed" || err == nil || called {
		t.Fatalf("executed=%v reason=%q err=%v reported=%v", executed, reason, err, called)
	}
}
