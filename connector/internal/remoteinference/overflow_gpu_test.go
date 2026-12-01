package remoteinference

import "testing"

// HasGPU and HasOwnGPU differ only for a GPU tier shared by another Mac: it
// counts for offloading but never replaces this Mac's own settings.
func TestOverflowGPUTierOwnership(t *testing.T) {
	var empty Overflow
	if empty.HasGPU() || empty.HasOwnGPU() {
		t.Fatal("an Overflow with no tiers must report neither GPU nor own GPU")
	}

	own := Overflow{GPU: &Tier{Name: "own"}}
	if !own.HasGPU() || !own.HasOwnGPU() {
		t.Fatal("a configured GPU tier is both available and own")
	}

	var shared Overflow
	shared.UseSharedGPU(&Tier{Name: "shared"})
	if !shared.HasGPU() {
		t.Fatal("a shared GPU tier must be available for offloading")
	}
	if shared.HasOwnGPU() {
		t.Fatal("a shared GPU tier must not count as this Mac's own")
	}

	// A cloud tier is always the owner's own consent, shared GPU or not.
	shared.Cloud = &Tier{Name: "cloud"}
	if !shared.HasOwnGPU() {
		t.Fatal("a cloud tier counts as own even beside a shared GPU")
	}

	// Sharing again replaces the previous shared tier.
	shared.UseSharedGPU(&Tier{Name: "shared2"})
	if shared.GPU.Name != "shared2" {
		t.Fatalf("UseSharedGPU did not replace the tier: %q", shared.GPU.Name)
	}
}
