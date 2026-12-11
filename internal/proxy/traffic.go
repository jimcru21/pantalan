package proxy

import "time"

// bounds are the upper bounds of the duration buckets; the last bucket,
// past them, holds the rest. Fixed buckets keep an App's minute the same
// size however busy it is.
var bounds = [...]time.Duration{
	5 * time.Millisecond, 10 * time.Millisecond, 25 * time.Millisecond, 50 * time.Millisecond,
	100 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond,
	time.Second, 2500 * time.Millisecond, 5 * time.Second, 10 * time.Second,
}

// counter is one App's Traffic since the last take.
type counter struct {
	requests, errors uint64
	buckets          [len(bounds) + 1]uint64
	slowest          time.Duration // the last bucket's upper bound
}

// add counts a request answered with status after d.
func (c *counter) add(d time.Duration, status int) {
	c.requests++
	if status >= 500 {
		c.errors++
	}
	i := 0
	for i < len(bounds) && d > bounds[i] {
		i++
	}
	c.buckets[i]++
	c.slowest = max(c.slowest, d)
}

// p95 is the upper bound of the bucket holding the 95th percentile, or
// the slowest request when that is the last bucket; 0 with no requests.
func (c *counter) p95() time.Duration {
	rank := (c.requests*95 + 99) / 100
	var seen uint64
	for i, n := range c.buckets {
		seen += n
		if seen >= rank && n > 0 {
			if i == len(bounds) {
				return c.slowest
			}
			return bounds[i]
		}
	}
	return 0
}
