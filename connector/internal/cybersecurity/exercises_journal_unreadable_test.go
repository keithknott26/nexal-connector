package cybersecurity

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A journal that exists but cannot be read is not the same as no journal: the
// run must fail rather than generate a fresh batch of exercise events, which
// would discard the retained event IDs the journal exists to preserve.
func TestRunExercisesFailsWhenJournalIsUnreadable(t *testing.T) {
	dir := t.TempDir()
	journal := filepath.Join(dir, "security-exercises", "pending.json")
	if err := os.MkdirAll(journal, 0700); err != nil {
		t.Fatal(err)
	}
	err := Canary{Directory: dir}.RunExercises(context.Background(), func(context.Context, Event) error {
		t.Fatal("delivered events despite an unreadable journal")
		return nil
	})
	if err == nil {
		t.Fatal("unreadable journal was treated as empty")
	}
	if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected a read failure, got not-exist: %v", err)
	}
	if info, statErr := os.Stat(journal); statErr != nil || !info.IsDir() {
		t.Fatalf("journal path was replaced or removed: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "security-exercises", "pending.tmp")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("a new journal was staged: %v", statErr)
	}
}
