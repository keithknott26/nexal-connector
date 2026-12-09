package lanshare

import (
	"reflect"
	"testing"
)

// `lan-share setup` reports only the first blocker and `lan-share status` prints
// the whole list, so the order must not follow map iteration: when both
// `sharing -l` and `diskutil info` fail, the same broken system would otherwise
// report a different reason from one run to the next.
func TestUnknownFactsBlockInAStableOrder(t *testing.T) {
	dir := shareDir(t)
	unknown := map[string]string{
		"whether the share already exists": "could not list share points",
		"the volume format of " + dir:      "could not read the volume information for " + dir,
		"a third fact":                     "reason",
	}
	want := []string{
		"could not determine a third fact: reason",
		"could not determine the volume format of " + dir + ": could not read the volume information for " + dir,
		"could not determine whether the share already exists: could not list share points",
	}
	// Map iteration is randomized per range, so repeating the call is what
	// exposes an order that depends on it.
	for i := 0; i < 50; i++ {
		plan, err := BuildPlan(Desired{Path: dir, Name: "Backups"}, State{Unknown: unknown})
		if err != nil {
			t.Fatalf("BuildPlan: %v", err)
		}
		if !reflect.DeepEqual(plan.Blocked, want) {
			t.Fatalf("run %d: blocked = %q, want %q", i, plan.Blocked, want)
		}
	}
}
