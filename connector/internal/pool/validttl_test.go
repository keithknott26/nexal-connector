package pool

import (
	"testing"
	"time"
)

func TestValidTTLBounds(t *testing.T) {
	cases := []struct {
		ttl  time.Duration
		want bool
	}{
		{-time.Second, false},
		{0, false},
		{time.Nanosecond, true},
		{time.Hour, true},
		{24 * time.Hour, true},
		{24*time.Hour + time.Nanosecond, false},
	}
	for _, c := range cases {
		if got := validTTL(c.ttl); got != c.want {
			t.Errorf("validTTL(%v) = %v, want %v", c.ttl, got, c.want)
		}
	}
}
