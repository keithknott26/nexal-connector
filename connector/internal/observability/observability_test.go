package observability

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestTransportPropagatesWithoutExportingSecrets(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	old := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	defer otel.SetTracerProvider(old)
	req, _ := http.NewRequestWithContext(context.Background(), "GET", "https://coordinator.test/api/hosts/private-id?token=private-query", nil)
	req.Header.Set("Authorization", "Bearer private-token")
	transport := Transport{Base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("traceparent") == "" {
			t.Fatal("missing trace context")
		}
		if r.Header.Get("Authorization") != "Bearer private-token" {
			t.Fatal("authentication changed")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("private body"))}, nil
	})}
	response, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(response.Body)
	_ = response.Body.Close()
	if req.Header.Get("traceparent") != "" {
		t.Fatal("modified caller request")
	}
	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("spans=%d", len(spans))
	}
	for _, attr := range spans[0].Attributes() {
		if strings.Contains(attr.Value.AsString(), "private") {
			t.Fatal("private request data exported")
		}
	}
}
func TestCollectorIsOptInAndRejectsUntrustedEndpoint(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	shutdown, err := Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_ = shutdown(context.Background())
	for _, endpoint := range []string{"http://remote.example:4318", "https://user:password@collector.test", "https://collector.test?token=secret"} {
		t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", endpoint)
		if _, err := Start(context.Background()); err == nil {
			t.Fatal("accepted invalid endpoint")
		}
	}
}
func TestCollectorRejectsMalformedAndPlaintextEndpoints(t *testing.T) {
	for _, endpoint := range []string{
		"https://collector.test#frag",
		"https://",
		"collector.test:4318",
		"ftp://collector.test",
		"http://collector.test:4318",
		"http://127.0.0.1.example:4318",
		"http://%zz",
	} {
		t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", endpoint)
		if shutdown, err := Start(context.Background()); err == nil {
			_ = shutdown(context.Background())
			t.Fatalf("accepted invalid endpoint %q", endpoint)
		}
	}
}

func TestOperationRedactsAllParameters(t *testing.T) {
	if Operation("/api/drive/private/financial.pdf") != "/api/drive" {
		t.Fatal("unexpected class")
	}
	if Operation("/api/hosts-private") != "other" {
		t.Fatal("prefix boundary missing")
	}
}

func TestRuntimeMetricsAreRealProcessReadings(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer provider.Shutdown(context.Background())
	if err := registerRuntimeMetrics(provider.Meter("test")); err != nil {
		t.Fatal(err)
	}
	var data metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &data); err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			found[m.Name] = true
			switch value := m.Data.(type) {
			case metricdata.Gauge[int64]:
				if len(value.DataPoints) != 1 || value.DataPoints[0].Value <= 0 {
					t.Fatalf("invalid %s", m.Name)
				}
			case metricdata.Sum[float64]:
				if len(value.DataPoints) != 1 || value.DataPoints[0].Value < 0 || !value.IsMonotonic {
					t.Fatalf("invalid %s", m.Name)
				}
			default:
				t.Fatalf("unexpected metric type %s", m.Name)
			}
		}
	}
	for _, name := range []string{"nexal.connector.runtime.heap.bytes", "nexal.connector.runtime.goroutines", "nexal.connector.runtime.gc.cpu.seconds"} {
		if !found[name] {
			t.Fatalf("missing %s", name)
		}
	}
}

func TestCapacityAndThreatScanLifecycles(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer provider.Shutdown(context.Background())
	m := provider.Meter("lifecycle-test")
	oldCapacity, oldActive, oldDuration, oldCompleted := capacity, active, scanDuration, scansCompleted
	defer func() {
		capacity, active, scanDuration, scansCompleted = oldCapacity, oldActive, oldDuration, oldCompleted
	}()
	capacity, _ = m.Int64UpDownCounter("capacity")
	active, _ = m.Int64UpDownCounter("active")
	scanDuration, _ = m.Float64Histogram("duration")
	scansCompleted, _ = m.Int64Counter("completed")
	ctx := context.Background()
	release := ExecutorCapacity(ctx)
	var data metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &data); err != nil {
		t.Fatal(err)
	}
	initial := map[string]int64{}
	for _, scope := range data.ScopeMetrics {
		for _, observed := range scope.Metrics {
			initial[observed.Name] = observed.Data.(metricdata.Sum[int64]).DataPoints[0].Value
		}
	}
	if got, ok := initial["active"]; !ok || got != 0 {
		t.Fatalf("idle active not observed: %v", initial)
	}
	if got := initial["capacity"]; got != 1 {
		t.Fatalf("capacity=%d", got)
	}
	active.Add(ctx, 1)
	secondRelease := ExecutorCapacity(ctx)
	if err := reader.Collect(ctx, &data); err != nil {
		t.Fatal(err)
	}
	for _, scope := range data.ScopeMetrics {
		for _, observed := range scope.Metrics {
			if observed.Name == "active" && observed.Data.(metricdata.Sum[int64]).DataPoints[0].Value != 1 {
				t.Fatal("second executor reset active tasks")
			}
		}
	}
	secondRelease()
	active.Add(ctx, -1)
	release()
	release() // cleanup must not undercount capacity
	finish := ThreatScan(ctx)
	finish("engine_failed")
	finish("completed") // deferred cleanup must not create a second scan
	if err := reader.Collect(ctx, &data); err != nil {
		t.Fatal(err)
	}
	for _, scope := range data.ScopeMetrics {
		for _, metric := range scope.Metrics {
			switch metric.Name {
			case "capacity":
				if metric.Data.(metricdata.Sum[int64]).DataPoints[0].Value != 0 {
					t.Fatal("capacity leaked")
				}
			case "duration":
				points := metric.Data.(metricdata.Histogram[float64]).DataPoints
				if len(points) != 1 || points[0].Count != 1 || points[0].Sum < 0 {
					t.Fatal("scan counted more than once")
				}
			case "completed":
				points := metric.Data.(metricdata.Sum[int64]).DataPoints
				if len(points) != 1 || points[0].Value != 1 {
					t.Fatal("invalid outcomes")
				}
				value, ok := points[0].Attributes.Value("outcome")
				if !ok || value.AsString() != "engine_failed" {
					t.Fatal("lost initial failure outcome")
				}
			}
		}
	}
}

func TestUnderlyingUnwrapsOnlyObservabilityTransport(t *testing.T) {
	base := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, nil })
	if _, ok := Underlying(Transport{Base: base}).(roundTripFunc); !ok {
		t.Fatal("wrapped transport was not unwrapped")
	}
	if _, ok := Underlying(base).(roundTripFunc); !ok {
		t.Fatal("unwrapped transport was altered")
	}
}

func TestPeerReaderPassesDataThrough(t *testing.T) {
	r := PeerReader{Reader: strings.NewReader("payload"), Context: context.Background()}
	got, err := io.ReadAll(r)
	if err != nil || string(got) != "payload" {
		t.Fatalf("read = %q, %v", got, err)
	}
}

func TestPeerTransferIgnoresInvalidInput(t *testing.T) {
	ctx := context.Background()
	PeerTransfer(ctx, "sent", 10)
	PeerTransfer(ctx, "received", 0)
	PeerTransfer(ctx, "bogus", 10)
}

func TestComputeCompletionFuncIsCallable(t *testing.T) {
	done := Compute(context.Background())
	done(true)
	Compute(context.Background())(false)
}

func TestStartIsNoopWithoutEndpoint(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	shutdown, err := Start(context.Background())
	if err != nil || shutdown == nil {
		t.Fatalf("Start without endpoint: err=%v, shutdown nil=%v; want no-op shutdown", err, shutdown == nil)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestStartRejectsUnsafeCollectorEndpoints(t *testing.T) {
	for _, endpoint := range []string{
		"http://collector.example.com",        // cleartext to a non-loopback host
		"ftp://127.0.0.1",                     // unsupported scheme
		"https://user:pass@collector.example", // embedded credentials
		"https://collector.example/?key=1",    // query string
		"https://collector.example/#frag",     // fragment
		"https://collector.example/?",         // empty query: the OTLP path would land in it
		"https://collector.example#",          // empty fragment: the OTLP path would land in it
		"https://",                            // no host
		"collector.example:4318",              // no scheme
		"http://[::1",                         // unparseable
	} {
		t.Run(endpoint, func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", endpoint)
			shutdown, err := Start(context.Background())
			if err == nil || shutdown != nil {
				t.Fatalf("Start(%q) accepted an unsafe endpoint", endpoint)
			}
			if strings.Contains(err.Error(), endpoint) {
				t.Fatalf("error leaks endpoint: %v", err)
			}
		})
	}
}

func TestStartAcceptsLoopbackCollectorAndShutsDown(t *testing.T) {
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer collector.Close()
	prevTraces, prevMeters := otel.GetTracerProvider(), otel.GetMeterProvider()
	defer func() { otel.SetTracerProvider(prevTraces); otel.SetMeterProvider(prevMeters) }()

	// httptest listens on 127.0.0.1 over cleartext HTTP, which Start allows for loopback only.
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", collector.URL+"/")
	shutdown, err := Start(context.Background())
	if err != nil || shutdown == nil {
		t.Fatalf("Start(%q): err=%v, shutdown nil=%v; want working collector setup", collector.URL, err, shutdown == nil)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

func TestOperationClassifiesEveryAllowlistedFamily(t *testing.T) {
	for _, family := range []string{"/api/hosts", "/api/attempts", "/api/drive", "/api/v2", "/api/home", "/api/mcp", "/api/enrollments", "/api/transfers"} {
		if got := Operation(family); got != family {
			t.Fatalf("Operation(%q) = %q, want exact family", family, got)
		}
		if got := Operation(family + "/abc/def"); got != family {
			t.Fatalf("Operation(%q) = %q, want family without parameters", family+"/abc/def", got)
		}
	}
	for _, path := range []string{"", "/", "/api", "/api/unknown", "/health"} {
		if got := Operation(path); got != "other" {
			t.Fatalf("Operation(%q) = %q, want other", path, got)
		}
	}
}

func TestTransportMarksFailuresAndNormalizesMethod(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	old := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	defer otel.SetTracerProvider(old)

	boom := io.ErrUnexpectedEOF
	failing := Transport{Base: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, boom })}
	req, _ := http.NewRequest("BREW", "https://coordinator.test/api/hosts/secret-id", strings.NewReader("body"))
	if _, err := failing.RoundTrip(req); err != boom {
		t.Fatalf("transport error not passed through: %v", err)
	}
	server := Transport{Base: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader("x"))}, nil
	})}
	req2, _ := http.NewRequest("GET", "https://coordinator.test/api/v2/thing", nil)
	resp, err := server.RoundTrip(req2)
	if err != nil || resp.StatusCode != 503 {
		t.Fatalf("resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	spans := recorder.Ended()
	if len(spans) != 2 {
		t.Fatalf("spans=%d", len(spans))
	}
	for i, span := range spans {
		if span.Status().Code.String() != "Error" {
			t.Fatalf("span %d status=%v, want Error", i, span.Status().Code)
		}
	}
	for _, attr := range spans[0].Attributes() {
		if attr.Key == "http.request.method" && attr.Value.AsString() != "OTHER" {
			t.Fatalf("method not normalized: %s", attr.Value.AsString())
		}
		if strings.Contains(attr.Value.String(), "secret") {
			t.Fatal("path parameter leaked")
		}
	}
}

func TestCountedBodyCountsBytesReadAndPropagatesEOF(t *testing.T) {
	var total int64
	calls := 0
	body := &countedBody{
		ReadCloser: io.NopCloser(strings.NewReader("hello world")),
		count:      func(n int64) { total += n; calls++ },
	}
	buf := make([]byte, 4)
	for {
		_, err := body.Read(buf)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if total != 11 {
		t.Errorf("counted %d bytes, want 11", total)
	}
	if calls != 3 {
		t.Errorf("count called %d times, want 3 (EOF read with n=0 must not count)", calls)
	}
}

// net/http recognises an empty request body only by identity with http.NoBody.
// Wrapping it made an empty POST go out chunked, with no Content-Length.
func TestTransportKeepsEmptyRequestBodyRecognisable(t *testing.T) {
	type seen struct {
		length   int64
		encoding []string
	}
	got := make(chan seen, 1)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got <- seen{r.ContentLength, r.TransferEncoding}
	}))
	defer server.Close()
	client := &http.Client{Transport: Transport{Base: http.DefaultTransport}}
	req, err := http.NewRequest("POST", server.URL+"/api/hosts", strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	if req.Body != http.NoBody {
		t.Fatal("test request does not carry http.NoBody")
	}
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if s := <-got; s.length != 0 || len(s.encoding) != 0 {
		t.Fatalf("empty body sent with Content-Length %d, Transfer-Encoding %v; want 0 and none", s.length, s.encoding)
	}
}

func TestComputeCompletionCountsOnlyOnce(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer provider.Shutdown(context.Background())
	m := provider.Meter("compute-test")
	oldActive, oldStarted, oldCompleted, oldDuration := active, started, completed, workDuration
	defer func() { active, started, completed, workDuration = oldActive, oldStarted, oldCompleted, oldDuration }()
	active, _ = m.Int64UpDownCounter("active")
	started, _ = m.Int64Counter("started")
	completed, _ = m.Int64Counter("completed")
	workDuration, _ = m.Float64Histogram("duration")
	ctx := context.Background()
	done := Compute(ctx)
	done(false)
	done(true) // a deferred second finish must not undercount active or recount the task
	var data metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &data); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, scope := range data.ScopeMetrics {
		for _, observed := range scope.Metrics {
			seen[observed.Name] = true
			switch observed.Name {
			case "active":
				if v := observed.Data.(metricdata.Sum[int64]).DataPoints[0].Value; v != 0 {
					t.Fatalf("active = %d after one task finished twice; want 0", v)
				}
			case "completed":
				points := observed.Data.(metricdata.Sum[int64]).DataPoints
				if len(points) != 1 || points[0].Value != 1 {
					t.Fatalf("completed points = %+v; want one count", points)
				}
				if v, ok := points[0].Attributes.Value("success"); !ok || v.AsBool() {
					t.Fatal("first outcome (failure) was not the one recorded")
				}
			case "duration":
				points := observed.Data.(metricdata.Histogram[float64]).DataPoints
				if len(points) != 1 || points[0].Count != 1 {
					t.Fatal("duration recorded more than once")
				}
			}
		}
	}
	for _, name := range []string{"active", "completed", "duration"} {
		if !seen[name] {
			t.Fatalf("missing %s", name)
		}
	}
}

// ThreatScan's outcome is a metric attribute, so an unrecognised value must be
// collapsed to "state_error" rather than exported verbatim: a caller passing an
// error string or a file path would otherwise leak content into telemetry and
// grow attribute cardinality without bound.
func TestThreatScanCollapsesUnknownOutcomes(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer provider.Shutdown(context.Background())
	m := provider.Meter("threat-scan-outcome-test")
	oldDuration, oldCompleted := scanDuration, scansCompleted
	defer func() { scanDuration, scansCompleted = oldDuration, oldCompleted }()
	scanDuration, _ = m.Float64Histogram("duration")
	scansCompleted, _ = m.Int64Counter("completed")
	ctx := context.Background()

	allowed := []string{"completed", "limited", "engine_unavailable", "engine_failed", "state_error"}
	for _, outcome := range allowed {
		ThreatScan(ctx)(outcome)
	}
	for _, outcome := range []string{"", "COMPLETED", "/Users/k/secret.txt", "open: permission denied"} {
		ThreatScan(ctx)(outcome)
	}

	var data metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &data); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, scope := range data.ScopeMetrics {
		for _, observed := range scope.Metrics {
			if observed.Name != "completed" {
				continue
			}
			for _, point := range observed.Data.(metricdata.Sum[int64]).DataPoints {
				value, ok := point.Attributes.Value("outcome")
				if !ok {
					t.Fatal("scan recorded without an outcome attribute")
				}
				got[value.AsString()] += point.Value
			}
		}
	}
	if len(got) != len(allowed) {
		t.Fatalf("outcome attribute escaped the allowlist: %v", got)
	}
	for _, outcome := range allowed {
		want := int64(1)
		if outcome == "state_error" {
			want = 5 // the explicit one plus the four unknown outcomes
		}
		if got[outcome] != want {
			t.Fatalf("outcome %q counted %d times, want %d (all: %v)", outcome, got[outcome], want, got)
		}
	}
}

// Cleartext is allowed only to loopback, and loopback has three spellings the
// check names explicitly. The existing acceptance test reaches only 127.0.0.1
// (httptest's address), so a regression that dropped the IPv6 literal or the
// hostname form -- e.g. comparing u.Host, which keeps the port and brackets,
// instead of u.Hostname() -- would refuse a local collector with no test failing.
// Start does not dial while building exporters, so no collector needs to listen.
func TestStartAcceptsEveryLoopbackSpellingOverCleartext(t *testing.T) {
	prevTraces, prevMeters := otel.GetTracerProvider(), otel.GetMeterProvider()
	defer func() { otel.SetTracerProvider(prevTraces); otel.SetMeterProvider(prevMeters) }()
	for _, endpoint := range []string{
		"http://127.0.0.1:4318",
		"http://localhost:4318",
		"http://LocalHost:4318", // hostnames are case-insensitive
		"http://[::1]:4318",
		"http://[::1]",
	} {
		t.Run(endpoint, func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", endpoint)
			shutdown, err := Start(context.Background())
			if err != nil || shutdown == nil {
				t.Fatalf("Start(%q) refused a loopback collector: %v", endpoint, err)
			}
			// Nothing listens, so the final flush may fail; only setup is under test.
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = shutdown(ctx)
		})
	}
}

func TestZeroTransportFallsBackToDefaultTransport(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") }))
	defer server.Close()
	req, err := http.NewRequest(http.MethodGet, server.URL+"/api/hosts", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := (Transport{}).RoundTrip(req)
	if err != nil {
		t.Fatalf("zero Transport did not use the default transport: %v", err)
	}
	body, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("unexpected response %d %q", response.StatusCode, body)
	}
	if Underlying(Transport{}) != http.DefaultTransport {
		t.Fatal("zero Transport did not unwrap to the transport it uses")
	}
}
