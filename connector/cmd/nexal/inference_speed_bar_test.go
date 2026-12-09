package main

import (
	"math"
	"strings"
	"testing"
)

func TestSpeedBarDrawsOneMarkPerTwoTokensPerSecond(t *testing.T) {
	for tps, want := range map[float64]int{0: 0, 1.9: 0, 2: 1, 41.5: 20, 120: speedBarWidth} {
		if got := speedBar(tps); got != strings.Repeat("#", want) {
			t.Errorf("speedBar(%v) = %q, want %d marks", tps, got, want)
		}
	}
}

// An answer delivered in one burst is timed over microseconds, so its speed is
// in the millions. That used to print a mark for every two tokens/s: megabytes
// of "#" on one line.
func TestSpeedBarStopsAtItsWidthForAnImplausibleSpeed(t *testing.T) {
	want := strings.Repeat("#", speedBarWidth) + "+"
	for _, tps := range []float64{120.1, 6.35e6, math.MaxFloat64, math.Inf(1)} {
		if got := speedBar(tps); got != want {
			t.Errorf("speedBar(%v) is %d characters, want the full bar and a +", tps, len(got))
		}
	}
}

// strings.Repeat panics on a negative count, and int(NaN) is whatever the CPU gives.
func TestSpeedBarDrawsNothingForASpeedThatIsNotPositive(t *testing.T) {
	for _, tps := range []float64{-1, -6.35e6, math.Inf(-1), math.NaN()} {
		if got := speedBar(tps); got != "" {
			t.Errorf("speedBar(%v) = %q, want nothing", tps, got)
		}
	}
}
