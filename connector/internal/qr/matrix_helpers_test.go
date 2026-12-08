package qr

import "testing"

func filledMatrix(size int, dark func(r, c int) bool) [][]bool {
	m := make([][]bool, size)
	for r := range m {
		m[r] = make([]bool, size)
		for c := range m[r] {
			m[r][c] = dark(r, c)
		}
	}
	return m
}

// TestPenaltyHandComputedMatrices pins penalty against two matrices whose
// scores are worked out by hand from ISO/IEC 18004 §7.8.3.3.
func TestPenaltyHandComputedMatrices(t *testing.T) {
	const size = 21
	// All light: rule 1 sees 42 runs of 21 (3+16 each = 798); rule 2 sees
	// 20*20 uniform blocks (1200); rule 3 never matches; rule 4 sees 0% dark,
	// a 50-point deviation (50/5*10 = 100).
	if got, want := penalty(filledMatrix(size, func(r, c int) bool { return false })), 798+1200+100; got != want {
		t.Errorf("all-light penalty = %d, want %d", got, want)
	}
	// Checkerboard: no run of 5, no uniform 2x2 block, no finder-like ratio,
	// and 221/441 dark is within 5% of half, so nothing is charged at all.
	if got := penalty(filledMatrix(size, func(r, c int) bool { return (r+c)%2 == 0 })); got != 0 {
		t.Errorf("checkerboard penalty = %d, want 0", got)
	}
}

// TestBalancePenaltyStepsAreSymmetric pins rule 4 on a version 1 symbol's 441
// modules. A step is charged only once a WHOLE five percent of deviation is
// reached, and equally on the light and the dark side: 199 dark (45.1%) and
// 242 dark (54.9%) are both inside the free band. Measuring from a truncated
// percentage used to charge the light side a step early.
func TestBalancePenaltyStepsAreSymmetric(t *testing.T) {
	const total = 441
	cases := []struct{ dark, want int }{
		{0, 100}, {total, 100},
		{220, 0}, {221, 0},
		{199, 0}, {242, 0}, // 45.1% and 54.9%: under one step either way
		{198, 10}, {243, 10}, // 44.9% and 55.1%: just past it
		{177, 10}, {264, 10}, // 40.1% and 59.9%
		{176, 20}, {265, 20}, // 39.9% and 60.1%
	}
	for _, tc := range cases {
		if got := balancePenalty(tc.dark, total); got != tc.want {
			t.Errorf("balancePenalty(%d, %d) = %d, want %d", tc.dark, total, got, tc.want)
		}
		if mirror := balancePenalty(total-tc.dark, total); mirror != balancePenalty(tc.dark, total) {
			t.Errorf("balancePenalty is not symmetric at %d dark: %d vs %d", tc.dark, balancePenalty(tc.dark, total), mirror)
		}
	}
}

// TestMaskBitSpotValues checks a few modules of each mask against
// ISO/IEC 18004 Table 10 worked by hand.
func TestMaskBitSpotValues(t *testing.T) {
	cases := []struct {
		mask, row, col int
		want           bool
	}{
		{0, 0, 0, true}, {0, 0, 1, false},
		{1, 0, 5, true}, {1, 1, 5, false},
		{2, 4, 3, true}, {2, 4, 4, false},
		{3, 1, 2, true}, {3, 1, 1, false},
		{4, 0, 0, true}, {4, 2, 0, false}, {4, 0, 3, false}, {4, 2, 3, true},
		{5, 0, 5, true}, {5, 1, 1, false}, {5, 1, 2, false},
		{6, 1, 1, true}, {6, 1, 3, false},
		{7, 0, 0, true}, {7, 1, 1, false}, {7, 2, 4, true},
	}
	for _, tc := range cases {
		if got := maskBit(tc.mask, tc.row, tc.col); got != tc.want {
			t.Errorf("maskBit(%d,%d,%d) = %v, want %v", tc.mask, tc.row, tc.col, got, tc.want)
		}
	}
}

func TestColumnReadsDownARow(t *testing.T) {
	m := [][]bool{{true, false}, {false, false}, {true, true}}
	got := column(m, 0)
	want := []bool{true, false, true}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("column(m,0) = %v, want %v", got, want)
		}
	}
	if len(column(m, 1)) != 3 {
		t.Errorf("column length = %d, want 3", len(column(m, 1)))
	}
}
