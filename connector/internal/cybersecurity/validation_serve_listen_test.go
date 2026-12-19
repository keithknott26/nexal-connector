package cybersecurity

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"
)

// serveOnLoopback points ServeValidation at a loopback listener for the test and
// returns a channel that yields the bound address once the listener is open.
func serveOnLoopback(t *testing.T) <-chan string {
	t.Helper()
	addrs := make(chan string, 1)
	orig := listenValidation
	t.Cleanup(func() { listenValidation = orig })
	listenValidation = func(network, address string) (net.Listener, error) {
		if _, port, err := net.SplitHostPort(address); err != nil || port != "48179" {
			t.Errorf("unexpected listen address %q", address)
		}
		l, err := net.Listen(network, "127.0.0.1:0")
		if err == nil {
			addrs <- l.Addr().String()
		}
		return l, err
	}
	return addrs
}

func networkGrant() ValidationRun {
	r := validationGrant()
	r.Module = "network_canary"
	r.TargetIP = "100.86.1.2"
	return r
}

func postValidation(addr string, r ValidationRun) (int, error) {
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/validation/"+r.ID, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+r.Nonce)
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

func TestServeValidationCompletesOnAuthorizedProbe(t *testing.T) {
	addrs := serveOnLoopback(t)
	r := networkGrant()
	reports := 0
	status := 0
	executed, reason, err := ServeValidation(context.Background(), r,
		func(context.Context) bool { return true },
		func(context.Context) error {
			code, err := postValidation(<-addrs, r)
			status = code
			return err
		},
		func(_ context.Context, e Event) error {
			reports++
			if e.Detector != "validation_network_canary" || e.EvidenceRef != "validation_"+r.ID {
				t.Errorf("unexpected event %+v", e)
			}
			return nil
		})
	if !executed || reason != "completed" || err != nil || reports != 1 || status != http.StatusNoContent {
		t.Fatalf("executed=%v reason=%q err=%v reports=%d status=%d", executed, reason, err, reports, status)
	}
}

func TestServeValidationSurfacesReportFailureAsCompletedNotExecuted(t *testing.T) {
	addrs := serveOnLoopback(t)
	r := networkGrant()
	reportErr := errors.New("evidence store down")
	status := 0
	executed, reason, err := ServeValidation(context.Background(), r,
		func(context.Context) bool { return true },
		func(context.Context) error {
			code, err := postValidation(<-addrs, r)
			status = code
			return err
		},
		func(context.Context, Event) error { return reportErr })
	if executed || reason != "completed" || !errors.Is(err, reportErr) || status != http.StatusServiceUnavailable {
		t.Fatalf("executed=%v reason=%q err=%v status=%d", executed, reason, err, status)
	}
}

func TestServeValidationReportsCancelledWhenReadyFailsAndClosesListener(t *testing.T) {
	addrs := serveOnLoopback(t)
	r := networkGrant()
	readyErr := errors.New("coordinator unreachable")
	var addr string
	executed, reason, err := ServeValidation(context.Background(), r,
		func(context.Context) bool { t.Error("authorized called"); return true },
		func(context.Context) error { addr = <-addrs; return readyErr },
		func(context.Context, Event) error { t.Error("report called"); return nil })
	if executed || reason != "cancelled" || !errors.Is(err, readyErr) {
		t.Fatalf("executed=%v reason=%q err=%v", executed, reason, err)
	}
	if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		c.Close()
		t.Fatal("listener still accepting after ServeValidation returned")
	}
}

func TestServeValidationFailsWhenContextEndsWithoutProbe(t *testing.T) {
	serveOnLoopback(t)
	r := networkGrant()
	ctx, cancel := context.WithCancel(context.Background())
	executed, reason, err := ServeValidation(ctx, r,
		func(context.Context) bool { return true },
		func(context.Context) error { cancel(); return nil },
		func(context.Context, Event) error { t.Error("report called"); return nil })
	if executed || reason != "execution_failed" || !errors.Is(err, context.Canceled) {
		t.Fatalf("executed=%v reason=%q err=%v", executed, reason, err)
	}
}
