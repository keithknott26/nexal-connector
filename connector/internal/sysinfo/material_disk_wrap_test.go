package sysinfo

import "testing"

// A free-space figure at or past 2^63 must not wrap the distance into a negative
// number that hides the change.
func TestMaterialDiskDistanceDoesNotWrap(t *testing.T) {
	cases := []struct{ prev, next uint64 }{
		{0, 1 << 63},
		{1 << 63, 0},
		{^uint64(0), 0},
		{1 << 62, 1<<63 + 1<<62},
	}
	for _, c := range cases {
		if !Material(Info{DiskFreeBytes: c.prev}, Info{DiskFreeBytes: c.next}) {
			t.Errorf("Material(%d -> %d) = false, want true", c.prev, c.next)
		}
	}
	if Material(Info{DiskFreeBytes: 1 << 63}, Info{DiskFreeBytes: 1<<63 + DiskChangeThreshold - 1}) {
		t.Error("a sub-threshold move near 2^63 counted as material")
	}
	if !Material(Info{DiskFreeBytes: 1<<63 + DiskChangeThreshold}, Info{DiskFreeBytes: 1 << 63}) {
		t.Error("a threshold-sized drop near 2^63 was not material")
	}
}
