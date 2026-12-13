package runtimebridge

import (
	"context"
	"errors"
	"os/exec"
	"testing"
)

// A nil or already-cancelled context must be refused before any policy work
// and, above all, before the command factory is asked for a process.
func TestRunLocalInferenceRefusesNilAndCancelledContextBeforeSpawning(t *testing.T) {
	f := newFixture(t)
	spawned := false
	factory := func(context.Context, Command) *exec.Cmd {
		spawned = true
		return exec.Command("/bin/false")
	}

	//lint:ignore SA1012 a nil context is the input under test
	if _, err := runLocalInference(nil, f.owner, f.job, factory); !errors.Is(err, ErrInput) { //nolint:staticcheck
		t.Fatalf("nil context: err=%v, want ErrInput", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := runLocalInference(ctx, f.owner, f.job, factory); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled context: err=%v, want context.Canceled", err)
	}

	if spawned {
		t.Fatal("command factory was called for a refused context")
	}
}
