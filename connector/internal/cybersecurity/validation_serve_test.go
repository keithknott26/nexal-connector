package cybersecurity

import (
	"context"
	"errors"
	"testing"
)

func TestServeValidationRejectsNonMeshDestinationsBeforeListening(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "0.0.0.0", "192.168.1.5", "8.8.8.8", "100.63.255.255", "100.128.0.0", "::1", "", "not-an-ip"} {
		r := validationGrant()
		r.Module = "network_canary"
		r.TargetIP = ip
		called := false
		executed, reason, err := ServeValidation(context.Background(), r,
			func(context.Context) bool { called = true; return true },
			func(context.Context) error { called = true; return nil },
			func(context.Context, Event) error { called = true; return nil })
		if executed || reason != "execution_failed" || err == nil || called {
			t.Fatalf("%q: executed=%v reason=%q err=%v callbacks=%v", ip, executed, reason, err, called)
		}
	}
}

func TestServeValidationReportsCancelledBeforeListening(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := validationGrant()
	r.Module = "network_canary"
	// Unbindable here, so a listen attempt would surface as sensor_unavailable.
	r.TargetIP = "100.127.255.254"
	called := false
	executed, reason, err := ServeValidation(ctx, r,
		func(context.Context) bool { called = true; return true },
		func(context.Context) error { called = true; return nil },
		func(context.Context, Event) error { called = true; return nil })
	if executed || reason != "cancelled" || !errors.Is(err, context.Canceled) || called {
		t.Fatalf("executed=%v reason=%q err=%v callbacks=%v", executed, reason, err, called)
	}
}
