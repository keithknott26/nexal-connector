//go:build darwin || linux

package runtimebridge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// pinModelManifest writes manifest bytes into the fixture's model directory and
// re-pins the owner config to them, as an installer would.
func pinModelManifest(t *testing.T, f *fixture, manifest []byte, pinned string) {
	t.Helper()
	modelDir := filepath.Join(f.dir, "model")
	if err := os.MkdirAll(modelDir, 0700); err != nil {
		t.Fatal(err)
	}
	if manifest != nil {
		put(t, filepath.Join(modelDir, "nexal-model-manifest.json"), manifest, 0600)
	}
	config := localConfig{1, modelDir, pinned, filepath.Join(f.dir, "receipt.json"), hash([]byte("receipt"))}
	f.owner.ConfigSHA256 = hash(putJSON(t, f.owner.Installation.Config, config))
}

// comparisonIdentity is the only source of the model family that gates a
// champion/challenger pair, so it must come from the pinned manifest and fail
// closed on anything the owner config does not vouch for.
func TestComparisonIdentityReadsOnlyThePinnedManifest(t *testing.T) {
	manifest := []byte(`{"model_type":"qwen3","architectures":["ignored"]}`)

	t.Run("pinned manifest yields model type and digest", func(t *testing.T) {
		f := newFixture(t)
		pinModelManifest(t, &f, manifest, hash(manifest))
		family, digest, err := comparisonIdentity(context.Background(), Candidate{Owner: f.owner})
		if err != nil || family != "qwen3" || digest != hash(manifest) {
			t.Fatalf("got %q %q %v", family, digest, err)
		}
	})
	t.Run("manifest that differs from the pin is refused", func(t *testing.T) {
		f := newFixture(t)
		pinModelManifest(t, &f, []byte(`{"model_type":"phi3"}`), hash(manifest))
		if family, digest, err := comparisonIdentity(context.Background(), Candidate{Owner: f.owner}); !errors.Is(err, ErrPolicy) || family != "" || digest != "" {
			t.Fatalf("got %q %q %v", family, digest, err)
		}
	})
	t.Run("missing manifest is refused", func(t *testing.T) {
		f := newFixture(t)
		pinModelManifest(t, &f, nil, hash(manifest))
		if _, _, err := comparisonIdentity(context.Background(), Candidate{Owner: f.owner}); !errors.Is(err, ErrPolicy) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("pinned but malformed manifest is refused", func(t *testing.T) {
		f := newFixture(t)
		bad := []byte(`{"model_type":`)
		pinModelManifest(t, &f, bad, hash(bad))
		if _, _, err := comparisonIdentity(context.Background(), Candidate{Owner: f.owner}); !errors.Is(err, ErrPolicy) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("unverified installation is refused before the manifest is read", func(t *testing.T) {
		f := newFixture(t)
		pinModelManifest(t, &f, manifest, hash(manifest))
		f.owner.ConfigSHA256 = hash([]byte("some other config"))
		if _, _, err := comparisonIdentity(context.Background(), Candidate{Owner: f.owner}); !errors.Is(err, ErrPolicy) {
			t.Fatalf("got %v", err)
		}
	})
}

func TestRunChampionChallengerRefusesMissingAdmission(t *testing.T) {
	got, err := RunChampionChallenger(context.Background(), ComparisonPlan{MaxTokens: 16}, nil)
	if !errors.Is(err, ErrInput) || got.SchemaVersion != 0 {
		t.Fatalf("got %+v %v", got, err)
	}
}
