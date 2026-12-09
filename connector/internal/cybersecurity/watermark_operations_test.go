package cybersecurity

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testOperation(kind string) WatermarkOperation {
	return WatermarkOperation{"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", kind, time.Now().Add(5 * time.Minute).UTC().Format(time.RFC3339)}
}
func TestWatermarkRegenerationIdempotentAndOptIn(t *testing.T) {
	c := Canary{Directory: t.TempDir()}
	ctx := context.Background()
	op := testOperation("regenerate")
	if err := c.ExecuteOperation(ctx, op, nil); err != nil {
		t.Fatal(err)
	}
	s, _ := c.Status()
	if s.OperationResult.Checks[0].Status != "blocked" {
		t.Fatal("disabled watermark rotated")
	}
	if err := c.Configure(true); err != nil {
		t.Fatal(err)
	}
	old, _ := c.Status()
	op.ID = "bbbbbbbb-bbbb-cccc-dddd-eeeeeeeeeeee"
	if err := c.ExecuteOperation(ctx, op, nil); err != nil {
		t.Fatal(err)
	}
	fresh, _ := c.Status()
	if fresh.Baseline == old.Baseline || fresh.OperationResult.Checks[0].Status != "passed" {
		t.Fatal("not regenerated")
	}
	if err := c.ExecuteOperation(ctx, op, nil); err != nil {
		t.Fatal(err)
	}
	replay, _ := c.Status()
	if replay.Baseline != fresh.Baseline {
		t.Fatal("duplicate rotated twice")
	}
	op.ExpiresAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	if c.ExecuteOperation(ctx, op, nil) == nil {
		t.Fatal("expired command executed")
	}
}
func TestWatermarkRotationRecoversWithoutFalseAlert(t *testing.T) {
	c := Canary{Directory: t.TempDir()}
	if err := c.Configure(true); err != nil {
		t.Fatal(err)
	}
	op := testOperation("regenerate")
	content := []byte("new private synthetic marker")
	err := c.locked(func(root *os.Root, s *CanaryState) error {
		name := "replacement-" + op.ID
		f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		f.Write(content)
		f.Close()
		s.Rotation = &watermarkRotation{op.ID, name, digest(content)}
		if err := saveCanary(root, s); err != nil {
			return err
		}
		return root.Rename(name, canaryName)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Tick(context.Background(), time.Now(), func(context.Context, Event) error {
		t.Fatal("false integrity alert after authorized rotation")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s, _ := c.Status()
	if s.Baseline != digest(content) || s.OperationResult.ID != op.ID {
		t.Fatal("rotation not recovered")
	}
}
func TestWatermarkSelfTestLeavesRealDecoyAndConfigUntouched(t *testing.T) {
	c := Canary{Directory: t.TempDir()}
	if err := c.Configure(true); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(c.Directory, "security-canary", canaryName)
	before, _ := os.ReadFile(path)
	if err := c.ExecuteOperation(context.Background(), testOperation("self_test"), func(_ context.Context, e Event) error {
		if e.Kind != "sensor_health" || e.Severity != "info" {
			t.Fatal("self-test misreported as threat")
		}
		return e.Validate(time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("modified active decoy")
	}
	s, _ := c.Status()
	checks := map[string]string{}
	for _, c := range s.OperationResult.Checks {
		checks[c.Name] = c.Status
	}
	if checks["watermark_integrity"] != "passed" || checks["report_delivery"] != "passed" || checks["scanner_configuration"] != "" || checks["outbound_sensor"] != "unavailable" {
		t.Fatal(checks)
	}
}
func TestRegenerationPreservesUnobservedAndUndeliveredEvidence(t *testing.T) {
	c := Canary{Directory: t.TempDir()}
	ctx := context.Background()
	if err := c.Configure(true); err != nil {
		t.Fatal(err)
	}
	before, _ := c.Status()
	path := filepath.Join(c.Directory, "security-canary", canaryName)
	if err := os.WriteFile(path, []byte("unexpected change"), 0600); err != nil {
		t.Fatal(err)
	}
	op := testOperation("regenerate")
	if err := c.ExecuteOperation(ctx, op, nil); err != nil {
		t.Fatal(err)
	}
	state, _ := c.Status()
	if state.Baseline != before.Baseline || state.OperationResult.Checks[0].Status != "blocked" {
		t.Fatal("erased unobserved evidence")
	}
	if err := c.Tick(ctx, time.Now(), nil); err == nil {
		t.Fatal("missing reporter accepted")
	}
	op.ID = "bbbbbbbb-bbbb-cccc-dddd-eeeeeeeeeeee"
	if err := c.ExecuteOperation(ctx, op, nil); err != nil {
		t.Fatal(err)
	}
	state, _ = c.Status()
	if state.OperationResult.Checks[0].Status != "blocked" {
		t.Fatal("erased undelivered evidence")
	}
	var delivered Event
	if err := c.Tick(ctx, time.Now(), func(_ context.Context, e Event) error { delivered = e; return nil }); err != nil {
		t.Fatal(err)
	}
	op.ID = "cccccccc-bbbb-cccc-dddd-eeeeeeeeeeee"
	if err := c.ExecuteOperation(ctx, op, nil); err != nil {
		t.Fatal(err)
	}
	reloaded := Canary{Directory: c.Directory}
	state, err := reloaded.Status()
	if err != nil {
		t.Fatal(err)
	}
	if state.OperationResult.Checks[0].Status != "passed" || state.LastEvent == nil || *state.LastEvent != delivered {
		t.Fatal("lost delivered incident on rotation/restart")
	}
}

func TestFinishRotationRejectsInvalidJournalAndFailedVerification(t *testing.T) {
	const id = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	good := digest([]byte("expected"))
	cases := map[string]*watermarkRotation{
		"bad id":       {"not-a-uuid", "replacement-not-a-uuid", good},
		"foreign file": {id, "../escape", good},
		"bad baseline": {id, "replacement-" + id, "short"},
		"mismatch":     {id, "replacement-" + id, good},
	}
	for name, rotation := range cases {
		t.Run(name, func(t *testing.T) {
			c := Canary{Directory: t.TempDir()}
			if err := c.Configure(true); err != nil {
				t.Fatal(err)
			}
			err := c.locked(func(root *os.Root, s *CanaryState) error {
				s.Rotation = rotation
				return finishRotation(root, s)
			})
			if err == nil {
				t.Fatal("finishRotation accepted a bad journal or unverified replacement")
			}
		})
	}
	if err := finishRotation(nil, &CanaryState{}); err != nil {
		t.Fatalf("nil rotation must be a no-op: %v", err)
	}
}

// A regeneration that created its replacement file and then failed the write,
// or was killed before the rotation was journaled, leaves that file behind with
// nothing referring to it. Retrying the same operation must replace it rather
// than fail the exclusive create forever.
func TestWatermarkRegenerationRecoversFromAbandonedReplacement(t *testing.T) {
	c := Canary{Directory: t.TempDir()}
	if err := c.Configure(true); err != nil {
		t.Fatal(err)
	}
	old, _ := c.Status()
	op := testOperation("regenerate")
	leftover := filepath.Join(c.Directory, "security-canary", "replacement-"+op.ID)
	if err := os.WriteFile(leftover, []byte("half-written"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.ExecuteOperation(context.Background(), op, nil); err != nil {
		t.Fatalf("retry after an abandoned replacement: %v", err)
	}
	s, _ := c.Status()
	if s.OperationResult == nil || s.OperationResult.ID != op.ID || s.OperationResult.Checks[0].Status != "passed" {
		t.Fatalf("operation result = %+v, want a passed regeneration", s.OperationResult)
	}
	if s.Baseline == old.Baseline || s.Baseline == digest([]byte("half-written")) || s.Status != "watching" {
		t.Fatalf("baseline %q status %q: the abandoned file must not become the decoy", s.Baseline, s.Status)
	}
	if _, err := os.Lstat(leftover); !os.IsNotExist(err) {
		t.Fatalf("replacement file still present: %v", err)
	}
	if err := c.Tick(context.Background(), time.Now(), func(context.Context, Event) error {
		t.Fatal("false integrity alert after recovered rotation")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
