package inference

import (
	"strings"
	"testing"
)

// RuntimePackages feeds pip install: every entry must be an exact pin so the
// private venv is reproducible, and callers must not be able to mutate the
// package list for later callers.
func TestRuntimePackagesAreExactPinsInOrder(t *testing.T) {
	got := RuntimePackages()
	want := []string{
		"mlx==" + RuntimeMLXVersion,
		"mlx-lm==" + RuntimeMLXLMVersion,
		"transformers==" + RuntimeTransformersVersion,
	}
	if len(got) != len(want) {
		t.Fatalf("RuntimePackages() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("RuntimePackages()[%d] = %q, want %q", i, got[i], want[i])
		}
		if strings.HasSuffix(got[i], "==") || strings.ContainsAny(got[i], "<>~* ") {
			t.Errorf("RuntimePackages()[%d] = %q is not an exact pin", i, got[i])
		}
	}
}

func TestRuntimePackagesReturnsFreshSlice(t *testing.T) {
	a := RuntimePackages()
	a[0] = "tampered"
	if b := RuntimePackages(); b[0] == "tampered" {
		t.Fatal("RuntimePackages() shares backing storage between calls")
	}
}
