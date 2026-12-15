package observability

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// Transport wraps both the request and the response body so payload volume is
// exported per direction. Only byte counts leave the process, never content.
func TestTransportCountsPayloadBytesPerDirection(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer provider.Shutdown(context.Background())
	oldPayload := payload
	defer func() { payload = oldPayload }()
	payload, _ = provider.Meter("payload-test").Int64Counter("payload")

	const sent, received = "request-body-17b!", "response-body-of-24-byte"
	transport := Transport{Base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if _, err := io.ReadAll(r.Body); err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(received))}, nil
	})}
	req, err := http.NewRequest("POST", "https://coordinator.test/api/transfers/x", strings.NewReader(sent))
	if err != nil {
		t.Fatal(err)
	}
	response, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	if body, _ := io.ReadAll(response.Body); string(body) != received {
		t.Fatalf("response body altered: %q", body)
	}
	_ = response.Body.Close()

	var data metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &data); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, scope := range data.ScopeMetrics {
		for _, observed := range scope.Metrics {
			for _, point := range observed.Data.(metricdata.Sum[int64]).DataPoints {
				direction, _ := point.Attributes.Value("direction")
				got[direction.AsString()] += point.Value
			}
		}
	}
	want := map[string]int64{"sent": int64(len(sent)), "received": int64(len(received))}
	if len(got) != len(want) || got["sent"] != want["sent"] || got["received"] != want["received"] {
		t.Fatalf("payload bytes = %v; want %v", got, want)
	}
}
