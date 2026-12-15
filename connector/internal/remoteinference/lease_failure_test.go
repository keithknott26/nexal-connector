package remoteinference

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
)

// A lease that fails to open is retried on the next poll rather than being treated as held, a lease that
// fails to close is not retried (the coordinator expires it), every call carries a deadline, and a runner
// without a Lease hook does nothing.
func TestHoldLeaseFailures(t *testing.T) {
	(&Runner{}).holdLease(context.Background(), []Task{{State: "ready"}}) // nil Lease: must not panic

	var calls []bool
	fail := true
	r := &Runner{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Lease: func(ctx context.Context, open bool) error {
			if _, ok := ctx.Deadline(); !ok {
				t.Fatalf("lease call without a deadline")
			}
			calls = append(calls, open)
			if fail {
				return errors.New("coordinator unavailable")
			}
			return nil
		}}
	ctx := context.Background()
	serving := []Task{{State: "running"}}

	r.holdLease(ctx, serving)
	if r.leased || len(calls) != 1 || !calls[0] {
		t.Fatalf("failed open: leased=%v calls=%v", r.leased, calls)
	}
	r.holdLease(ctx, serving) // not held, so the next poll tries again
	if r.leased || len(calls) != 2 || !calls[1] {
		t.Fatalf("failed open not retried: leased=%v calls=%v", r.leased, calls)
	}
	fail = false
	r.holdLease(ctx, serving)
	if !r.leased || len(calls) != 3 || !calls[2] {
		t.Fatalf("open after retry: leased=%v calls=%v", r.leased, calls)
	}

	fail = true
	r.holdLease(ctx, nil)
	if r.leased || len(calls) != 4 || calls[3] {
		t.Fatalf("failed close: leased=%v calls=%v", r.leased, calls)
	}
	r.holdLease(ctx, nil) // a failed close is given up, not repeated every poll
	if len(calls) != 4 {
		t.Fatalf("failed close retried: %v", calls)
	}
}
