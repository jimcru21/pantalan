// Package poll bounds independent Dashboard polling reads.
package poll

import (
	"context"
	"slices"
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

// Job runs a read and returns any reads that depend on its result.
type Job func() []Job

// Run consumes jobs in order, giving newly unblocked reads priority.
// All reads share the same cap, including dependent reads.
func Run(ctx context.Context, jobs []Job) {
	slices.Reverse(jobs)
	ready := sync.NewCond(&sync.Mutex{})
	active := 0
	For(ctx, maxInFlight, func(int) {
		ready.L.Lock()
		defer ready.L.Unlock()
		for ctx.Err() == nil {
			if len(jobs) == 0 {
				if active == 0 {
					return
				}
				ready.Wait()
				continue
			}
			last := len(jobs) - 1
			job := jobs[last]
			jobs[last] = nil
			jobs = jobs[:last]
			active++
			ready.L.Unlock()
			next := job()
			ready.L.Lock()
			active--
			jobs = append(jobs, next...)
			if len(next) > 0 || active == 0 {
				ready.Broadcast()
			}
		}
	})
}
