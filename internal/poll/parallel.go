// Package poll bounds independent Dashboard polling reads.
package poll

import (
	"context"
	"sync"
	"sync/atomic"
)

// Keep a few stalled reads from consuming the whole minute without
// starting a read for every subject at once.
const maxInFlight = 8

// For runs read for each index with at most eight reads in flight. It
// stops dispatching on cancellation and waits for started reads. The
// reads own their timeouts and can store results at their own indices.
func For(ctx context.Context, n int, read func(int)) {
	if n <= 1 {
		if n == 1 && ctx.Err() == nil {
			read(0)
		}
		return
	}
	var next atomic.Int64
	var workers sync.WaitGroup
	for range min(n, maxInFlight) {
		workers.Go(func() {
			for ctx.Err() == nil {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				read(i)
			}
		})
	}
	workers.Wait()
}
