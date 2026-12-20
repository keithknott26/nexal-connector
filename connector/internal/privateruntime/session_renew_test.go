package privateruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

// renewFake answers RenewRuntime with a scripted result and signals each call.
type renewFake struct {
	*fake
	lease   func() (Lease, error)
	renewed chan struct{}
}

func (f *renewFake) RenewRuntime(context.Context, string, string) (Lease, error) {
	lease, err := f.lease()
	select {
	case f.renewed <- struct{}{}:
	default:
	}
	return lease, err
}

func readLeaseExpiry(t *testing.T, path string) int64 {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var lease struct {
		ExpiresAt int64 `json:"expiresAt"`
	}
	if err := json.Unmarshal(raw, &lease); err != nil {
		t.Fatal(err)
	}
	return lease.ExpiresAt
}

// The renewal ticker fires every 10 seconds, so these subtests each wait for
// one real renewal. They run in parallel to keep the package near that bound.
func TestLeaseRenewal(t *testing.T) {
	t.Run("successful renewal extends the lease file", func(t *testing.T) {
		t.Parallel()
		base, m := fixture(t)
		f := &renewFake{fake: base, renewed: make(chan struct{}, 1), lease: func() (Lease, error) {
			now := time.Now()
			return Lease{1, now, now.Add(30 * time.Second)}, nil
		}}
		m.API = f
		m.Poll = 50 * time.Millisecond
		m.Run = func(ctx context.Context, _, path string) error {
			before := readLeaseExpiry(t, path)
			select {
			case <-f.renewed:
			case <-ctx.Done():
				return errors.New("runtime cancelled before renewal")
			case <-time.After(15 * time.Second):
				return errors.New("lease never renewed")
			}
			// The renewer writes the file after RenewRuntime returns; give it a moment.
			deadline := time.Now().Add(2 * time.Second)
			for readLeaseExpiry(t, path) <= before {
				if time.Now().After(deadline) {
					return errors.New("renewal did not extend the lease file")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if ctx.Err() != nil {
				return errors.New("successful renewal cancelled the runtime")
			}
			return nil
		}
		if err := m.once(context.Background()); err != nil {
			t.Fatal(err)
		}
		if f.closed != 1 {
			t.Fatalf("session closed %d times, want 1", f.closed)
		}
	})

	for name, lease := range map[string]func() (Lease, error){
		"renewal error stops the runtime": func() (Lease, error) {
			return Lease{}, errors.New("coordinator refused renewal")
		},
		"invalid renewed lease stops the runtime": func() (Lease, error) {
			now := time.Now()
			return Lease{2, now, now.Add(30 * time.Second)}, nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			base, m := fixture(t)
			f := &renewFake{fake: base, renewed: make(chan struct{}, 1), lease: lease}
			m.API = f
			m.Poll = 50 * time.Millisecond
			m.Run = func(ctx context.Context, _, _ string) error {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(15 * time.Second):
					return errors.New("runtime kept running after a failed renewal")
				}
			}
			if err := m.once(context.Background()); !errors.Is(err, context.Canceled) {
				t.Fatalf("once = %v, want context.Canceled", err)
			}
			if entries, _ := os.ReadDir(m.Root); len(entries) != 0 || f.closed != 1 {
				t.Fatalf("session not cleaned: %d entries, closed %d", len(entries), f.closed)
			}
		})
	}
}
