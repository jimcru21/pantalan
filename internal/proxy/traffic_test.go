package proxy

import (
	"testing"
	"time"
)

func TestP95IsTheUpperBoundOfTheBucketHoldingThe95thPercentile(t *testing.T) {
	for _, tc := range []struct {
		name      string
		durations map[time.Duration]int // a duration and how many took it
		want      time.Duration
	}{
		{"one request", map[time.Duration]int{7 * time.Millisecond: 1}, 10 * time.Millisecond},
		{"the 95th of 100", map[time.Duration]int{3 * time.Millisecond: 90, 40 * time.Millisecond: 5, 3 * time.Second: 5}, 50 * time.Millisecond},
		{"one past it", map[time.Duration]int{3 * time.Millisecond: 94, 3 * time.Second: 6}, 5 * time.Second},
		{"past the last bound: the slowest", map[time.Duration]int{time.Millisecond: 5, 20 * time.Second: 90, 42 * time.Second: 5}, 42 * time.Second},
	} {
		var c counter
		for d, n := range tc.durations {
			for range n {
				c.add(d, 200)
			}
		}
		if got := c.p95(); got != tc.want {
			t.Errorf("%s: p95 = %v, want %v", tc.name, got, tc.want)
		}
	}
}
