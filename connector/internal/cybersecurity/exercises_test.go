package cybersecurity

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExercisesRealIntegrityAndHonestCoverage(t *testing.T) {
	dir := t.TempDir()
	canary := Canary{Directory: dir}
	checks, err := canary.ExerciseChecks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, check := range checks {
		got[check.Name] = check.Status
	}
	if got["canary_integrity"] != "detected" || got["canary_file_read"] != "missed" || got["synthetic_credential_use"] != "unavailable" || len(got) != 3 {
		t.Fatalf("dishonest coverage: %+v", got)
	}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if entry.IsDir() && (len(entry.Name()) > 14 && entry.Name()[:14] == "read-exercise-") {
			t.Fatal("exercise artifact leaked")
		}
	}
}
func TestExerciseJournalRetryAndCancellation(t *testing.T) {
	dir := t.TempDir()
	canary := Canary{Directory: dir}
	firstID := ""
	err := canary.RunExercises(context.Background(), func(_ context.Context, event Event) error { firstID = event.EventID; return errors.New("offline") })
	if err == nil {
		t.Fatal("delivery failure lost")
	}
	if _, err = os.Stat(filepath.Join(dir, "security-exercises", "pending.json")); err != nil {
		t.Fatal("missing retry journal")
	}
	count := 0
	err = canary.RunExercises(context.Background(), func(_ context.Context, event Event) error {
		if count == 0 && event.EventID != firstID {
			t.Fatal("changed retry identity")
		}
		count++
		return nil
	})
	if err != nil || count != 3 {
		t.Fatalf("retry failed: %v count%d", err, count)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if canary.RunExercises(ctx, func(context.Context, Event) error { t.Fatal("ran disconnected"); return nil }) == nil {
		t.Fatal("cancellation ignored")
	}
}

func TestExerciseJournalRejectsCorruptOrOversizedState(t *testing.T) {
	cases := map[string]string{
		"corrupt":   "{not json",
		"oversized": "[" + strings.Repeat(" ", 16384) + "]",
		"too many":  "[{},{},{},{},{},{},{},{},{}]",
	}
	for name, journal := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			directory := filepath.Join(dir, "security-exercises")
			if err := os.Mkdir(directory, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(directory, "pending.json"), []byte(journal), 0600); err != nil {
				t.Fatal(err)
			}
			err := Canary{Directory: dir}.RunExercises(context.Background(), func(context.Context, Event) error { t.Fatal("delivered from invalid journal"); return nil })
			if err == nil || err.Error() != "invalid exercise journal" {
				t.Fatalf("invalid journal accepted: %v", err)
			}
		})
	}
}

func TestExerciseJournalDropsStaleInvalidEventsButKeepsFreshOnes(t *testing.T) {
	dir := t.TempDir()
	canary := Canary{Directory: dir}
	if err := canary.RunExercises(context.Background(), func(context.Context, Event) error { return errors.New("offline") }); err == nil {
		t.Fatal("delivery failure lost")
	}
	path := filepath.Join(dir, "security-exercises", "pending.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var events []Event
	if err = json.Unmarshal(raw, &events); err != nil {
		t.Fatal(err)
	}
	// Invalidate the first event (bad schema version) while it is still fresh.
	events[0].SchemaVersion = 99
	raw, _ = json.Marshal(events)
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if canary.RunExercises(context.Background(), func(context.Context, Event) error { return nil }) == nil {
		t.Fatal("invalid fresh event accepted")
	}
	if _, err = os.Stat(path); err != nil {
		t.Fatal("fresh invalid journal must be kept for inspection")
	}
	// Age it past seven days: the journal is discarded instead of wedging forever.
	events[0].ObservedAt = time.Now().Add(-8 * 24 * time.Hour).UTC().Format(TimeLayout)
	raw, _ = json.Marshal(events)
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = canary.RunExercises(context.Background(), func(context.Context, Event) error { return nil }); err != nil {
		t.Fatalf("stale journal not discarded: %v", err)
	}
	if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stale journal still present")
	}
}

func TestExerciseChecksRejectsCancelledContextAndUnusableDirectory(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if checks, err := (Canary{Directory: t.TempDir()}).ExerciseChecks(ctx); !errors.Is(err, context.Canceled) || checks != nil {
		t.Fatalf("cancelled context not honoured: %v %+v", err, checks)
	}
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	if checks, err := (Canary{Directory: missing}).ExerciseChecks(context.Background()); err == nil || checks != nil {
		t.Fatalf("unusable directory accepted: %v %+v", err, checks)
	}
}

func TestExerciseChecksReturnsContextErrorWhenAlreadyCancelled(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	checks, err := (Canary{Directory: dir}).ExerciseChecks(ctx)
	if !errors.Is(err, context.Canceled) || checks != nil {
		t.Fatalf("checks=%v err=%v", checks, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("cancelled exercise left artifacts: %v", entries)
	}
}

func TestRunExercisesRejectsCancelledContextAndNonDirectoryExerciseRoot(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	report := func(context.Context, Event) error { called = true; return nil }
	if err := (Canary{Directory: t.TempDir()}).RunExercises(ctx, report); !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "security-exercises"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := (Canary{Directory: dir}).RunExercises(context.Background(), report); err == nil {
		t.Fatal("expected error when exercise root is a regular file")
	}
	if called {
		t.Fatal("report must not be called on rejected runs")
	}
}

func TestTestIntegrityFailsOnUnusableDirectoryAndLeavesNoArtifacts(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	if err := (Canary{Directory: missing}).testIntegrity(context.Background()); err == nil {
		t.Fatal("unusable directory accepted")
	}

	dir := t.TempDir()
	if err := (Canary{Directory: dir}).testIntegrity(context.Background()); err != nil {
		t.Fatalf("integrity self-test failed on a healthy directory: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("self-test left artifacts behind: %v", entries)
	}
}

func TestRunExercisesFailsWhenCanaryDirectoryIsMissing(t *testing.T) {
	// Mkdir fails with ENOENT, not ErrExist, so the run must stop before
	// creating a journal or delivering anything.
	missing := filepath.Join(t.TempDir(), "absent")
	err := Canary{Directory: missing}.RunExercises(context.Background(), func(context.Context, Event) error {
		t.Fatal("delivered without an exercise directory")
		return nil
	})
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err=%v, want ErrNotExist", err)
	}
	if _, statErr := os.Stat(missing); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("missing canary directory was created: %v", statErr)
	}
}

func TestRunExercisesCancelledMidDeliveryKeepsJournalForRetry(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	delivered := 0
	err := Canary{Directory: dir}.RunExercises(ctx, func(context.Context, Event) error {
		delivered++
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || delivered != 1 {
		t.Fatalf("err=%v delivered=%d, want Canceled after one delivery", err, delivered)
	}
	data, err := os.ReadFile(filepath.Join(dir, "security-exercises", "pending.json"))
	if err != nil {
		t.Fatalf("journal must survive cancellation: %v", err)
	}
	var pending []Event
	if err = json.Unmarshal(data, &pending); err != nil || len(pending) != 3 {
		t.Fatalf("journal=%s err=%v, want all three events retained", data, err)
	}
	if _, err = os.Stat(filepath.Join(dir, "security-exercises", "pending.tmp")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary journal left behind: %v", err)
	}
}

// The exercise journal lives under the canary directory; a symlink planted in
// its place must not redirect journal writes (or the delivered events) into a
// directory the connector does not own.
func TestRunExercisesRefusesSymlinkedExerciseDirectory(t *testing.T) {
	dir := t.TempDir()
	elsewhere := t.TempDir()
	if err := os.Symlink(elsewhere, filepath.Join(dir, "security-exercises")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	err := Canary{Directory: dir}.RunExercises(context.Background(), func(context.Context, Event) error {
		t.Fatal("delivered through a symlinked exercise directory")
		return nil
	})
	if err == nil || err.Error() != "invalid exercise directory" {
		t.Fatalf("err=%v, want invalid exercise directory", err)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Fatalf("symlink target was written to: %v", entries)
	}
}
