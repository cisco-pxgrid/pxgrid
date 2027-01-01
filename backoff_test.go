package pxgrid

import (
	"testing"
	"time"
)

func TestBackoff(t *testing.T) {
	const lo, hi = 100 * time.Millisecond, time.Second
	for _, tc := range []struct {
		round int
		want  time.Duration // upper bound; jitter takes off up to half
	}{
		{1, lo},
		{2, 2 * lo},
		{4, 8 * lo},
		{5, hi}, // 16 * lo, capped
		{1000, hi},
	} {
		for range 100 {
			if d := backoff(lo, hi, tc.round); d < tc.want/2 || d > tc.want {
				t.Fatalf("backoff(round %d) = %v, want in [%v, %v]", tc.round, d, tc.want/2, tc.want)
			}
		}
	}
	// Large values must not overflow into a short wait.
	const year = 365 * 24 * time.Hour
	if d := backoff(time.Hour, 100*year, 64); d < 50*year {
		t.Errorf("backoff with large bounds = %v, want >= %v", d, 50*year)
	}
}
