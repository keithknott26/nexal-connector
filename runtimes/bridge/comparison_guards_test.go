package runtimebridge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func comparisonPrompt(t *testing.T, body []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "prompt")
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	// Resolve macOS /var symlinks as required by the native reader.
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func qwenPhiIdentity(champion, challenger string) identityReader {
	return func(_ context.Context, c Candidate) (string, string, error) {
		if c.Owner.ConfigSHA256 == "champion" {
			return "qwen3", champion, nil
		}
		return "phi3", challenger, nil
	}
}

// Every refusal before admission must leave the caller's scheduler untouched:
// no reservation is taken and no inference process is started.
func TestComparisonRejectsBeforeAdmission(t *testing.T) {
	good := comparisonPrompt(t, []byte("Summarize evidence"))
	blank := comparisonPrompt(t, []byte(" \n\t "))
	invalidUTF8 := comparisonPrompt(t, []byte{0xff, 0xfe, 'x'})
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	plan := func(path string, tokens int) ComparisonPlan {
		return ComparisonPlan{PromptPath: path, MaxTokens: tokens,
			Champion:   Candidate{Owner: OwnerPolicy{ConfigSHA256: "champion"}},
			Challenger: Candidate{Owner: OwnerPolicy{ConfigSHA256: "challenger"}}}
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	identityErr := func(context.Context, Candidate) (string, string, error) { return "", "", ErrPolicy }

	cases := []struct {
		name     string
		ctx      context.Context
		plan     ComparisonPlan
		identity identityReader
		noAcq    bool
		want     error
	}{
		{"zero tokens", context.Background(), plan(good, 0), qwenPhiIdentity(a, b), false, ErrInput},
		{"too many tokens", context.Background(), plan(good, 513), qwenPhiIdentity(a, b), false, ErrInput},
		{"nil context", nil, plan(good, 16), qwenPhiIdentity(a, b), false, ErrInput},
		{"nil acquire", context.Background(), plan(good, 16), qwenPhiIdentity(a, b), true, ErrInput},
		{"cancelled context", cancelled, plan(good, 16), qwenPhiIdentity(a, b), false, context.Canceled},
		{"identity failure", context.Background(), plan(good, 16), identityErr, false, ErrPolicy},
		{"uppercase digest", context.Background(), plan(good, 16), qwenPhiIdentity(strings.ToUpper(a), b), false, ErrPolicy},
		{"short digest", context.Background(), plan(good, 16), qwenPhiIdentity(a, "bb"), false, ErrPolicy},
		{"same digest", context.Background(), plan(good, 16), qwenPhiIdentity(a, a), false, ErrPolicy},
		{"missing prompt", context.Background(), plan(filepath.Join(t.TempDir(), "absent"), 16), qwenPhiIdentity(a, b), false, ErrInput},
		{"blank prompt", context.Background(), plan(blank, 16), qwenPhiIdentity(a, b), false, ErrInput},
		{"invalid UTF-8 prompt", context.Background(), plan(invalidUTF8, 16), qwenPhiIdentity(a, b), false, ErrInput},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			acquired, runs := 0, 0
			var acquire AcquireComparisonJob = func(_ context.Context, role, model string) (LocalJob, func(), error) {
				acquired++
				return LocalJob{AttemptID: role, ModelManifestSHA256: model}, func() {}, nil
			}
			if tc.noAcq {
				acquire = nil
			}
			runner := func(context.Context, OwnerPolicy, LocalJob) (InferenceResult, error) {
				runs++
				return InferenceResult{}, nil
			}
			got, err := runComparison(tc.ctx, tc.plan, acquire, tc.identity, runner)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if acquired != 0 || runs != 0 {
				t.Fatalf("acquired %d, ran %d; want neither", acquired, runs)
			}
			if got.Challenger != nil || got.Champion.Text != "" {
				t.Fatalf("result leaked from refused comparison: %+v", got)
			}
		})
	}
}

// A primary admission that cannot be trusted fails the whole comparison and
// never reaches the runner; a reservation that was granted is still released.
func TestComparisonRejectsUntrustedPrimaryAdmission(t *testing.T) {
	path := comparisonPrompt(t, []byte("Summarize evidence"))
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	plan := ComparisonPlan{PromptPath: path, MaxTokens: 16,
		Champion:   Candidate{Owner: OwnerPolicy{ConfigSHA256: "champion"}},
		Challenger: Candidate{Owner: OwnerPolicy{ConfigSHA256: "challenger"}}}
	admissionErr := errors.New("scheduler full")

	cases := []struct {
		name        string
		job         func(model string) LocalJob
		noRelease   bool
		acquireErr  error
		want        error
		wantRelease int
	}{
		{"acquire error", func(m string) LocalJob { return LocalJob{AttemptID: "x", ModelManifestSHA256: m} }, false, admissionErr, admissionErr, 0},
		{"nil release", func(m string) LocalJob { return LocalJob{AttemptID: "x", ModelManifestSHA256: m} }, true, nil, ErrAdmission, 0},
		{"snapshot for another model", func(string) LocalJob { return LocalJob{AttemptID: "x", ModelManifestSHA256: b} }, false, nil, ErrAdmission, 1},
		{"missing attempt ID", func(m string) LocalJob { return LocalJob{ModelManifestSHA256: m} }, false, nil, ErrAdmission, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			acquired, released, runs := 0, 0, 0
			acquire := func(_ context.Context, _ string, model string) (LocalJob, func(), error) {
				acquired++
				if tc.acquireErr != nil {
					return LocalJob{}, nil, tc.acquireErr
				}
				if tc.noRelease {
					return tc.job(model), nil, nil
				}
				return tc.job(model), func() { released++ }, nil
			}
			runner := func(context.Context, OwnerPolicy, LocalJob) (InferenceResult, error) {
				runs++
				return InferenceResult{Text: "unexpected"}, nil
			}
			_, err := runComparison(context.Background(), plan, acquire, qwenPhiIdentity(a, b), runner)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if acquired != 1 || runs != 0 || released != tc.wantRelease {
				t.Fatalf("acquired %d, ran %d, released %d; want 1, 0, %d", acquired, runs, released, tc.wantRelease)
			}
		})
	}
}

// If the caller is cancelled while the shadow run is in flight, the comparison
// reports the cancellation rather than a quietly "unavailable" challenger.
func TestComparisonPropagatesCancellationDuringShadowRun(t *testing.T) {
	path := comparisonPrompt(t, []byte("Summarize evidence"))
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	plan := ComparisonPlan{PromptPath: path, MaxTokens: 16,
		Champion:   Candidate{Owner: OwnerPolicy{ConfigSHA256: "champion"}},
		Challenger: Candidate{Owner: OwnerPolicy{ConfigSHA256: "challenger"}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	released := 0
	acquire := func(_ context.Context, role, model string) (LocalJob, func(), error) {
		return LocalJob{AttemptID: role, ModelManifestSHA256: model}, func() { released++ }, nil
	}
	runner := func(_ context.Context, _ OwnerPolicy, j LocalJob) (InferenceResult, error) {
		if j.AttemptID == "challenger" {
			cancel()
			return InferenceResult{}, ErrProcess
		}
		return InferenceResult{AttemptID: j.AttemptID, Text: "primary"}, nil
	}
	got, err := runComparison(ctx, plan, acquire, qwenPhiIdentity(a, b), runner)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if released != 2 || got.Challenger != nil || got.ChallengerStatus != "unavailable" || got.Champion.Text != "primary" {
		t.Fatalf("released %d, result %+v", released, got)
	}
}
