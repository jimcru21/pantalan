package nodeinfo

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// The containers tab and each Database's Overview ask for the stats of
// different containers: one asking must not lose the others' CPU.
func TestStatsKeepsTheCPUOfContainersAnotherCallerAsksFor(t *testing.T) {
	var mu sync.Mutex
	samples := map[string]uint64{}
	d := fakeDockerd(t, "1.47", func(w http.ResponseWriter, r *http.Request) {
		id := strings.Split(r.URL.Path, "/")[3]
		mu.Lock()
		samples[id]++
		n := samples[id]
		mu.Unlock()
		// Each sample: a second of system time, a quarter of it this container's.
		fmt.Fprintf(w, `{"cpu_stats":{"cpu_usage":{"total_usage":%d},"system_cpu_usage":%d,"online_cpus":1},"memory_stats":{"usage":10,"limit":20}}`, n*250, n*1000)
	})

	d.Stats(t.Context(), "1.47", []string{"a"})
	d.Stats(t.Context(), "1.47", []string{"b"})
	got := d.Stats(t.Context(), "1.47", []string{"a"})["a"]
	if !got.HasCPU || got.CPUPercent != 25 {
		t.Errorf("a's second sample = %+v, want 25 %% CPU", got)
	}
	if got.CPUTotal != 500 || got.SystemCPUTotal != 2000 || got.OnlineCPUs != 1 {
		t.Errorf("a's second sample = %+v, want its counters 500 of 2000 ns on 1 CPU", got)
	}
}
