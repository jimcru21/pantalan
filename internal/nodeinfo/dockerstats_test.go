package nodeinfo

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
)

func TestReadContainerFiltersDocker(t *testing.T) {
	for _, tc := range []struct {
		name, label, containers string
		listFails, statsFail    bool
		wantStats               bool
	}{
		{name: "app", label: domain.DeploymentLabel, containers: "running", wantStats: true},
		{name: "database", label: domain.DatabaseLabel, containers: "running", wantStats: true},
		{name: "missing", label: domain.DeploymentLabel},
		{name: "stopped", label: domain.DatabaseLabel, containers: "exited"},
		{name: "list error", label: domain.DeploymentLabel, listFails: true},
		{name: "stats error", label: domain.DatabaseLabel, containers: "running", statsFail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := fakeDockerd(t, "1.47", func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1.47/containers/json":
					var filters map[string][]string
					want := map[string][]string{"label": {tc.label + "=target"}, "status": {"running"}}
					if err := json.Unmarshal([]byte(r.URL.Query().Get("filters")), &filters); err != nil ||
						!reflect.DeepEqual(filters, want) || r.URL.Query().Get("all") == "1" {
						t.Errorf("container list query = %s, want running containers filtered by %s=target", r.URL.RawQuery, tc.label)
					}
					switch {
					case tc.listFails:
						http.Error(w, "list failed", http.StatusInternalServerError)
					case tc.containers == "":
						fmt.Fprint(w, `[]`)
					default:
						fmt.Fprintf(w, `[{"Id":"match","State":%q,"Labels":{%q:"target"}}]`, tc.containers, tc.label)
					}
				case "/v1.47/containers/match/stats":
					if tc.containers != "running" {
						t.Errorf("requested stats for a %s container", tc.name)
					}
					if tc.statsFail {
						http.Error(w, "gone", http.StatusNotFound)
						return
					}
					fmt.Fprint(w, `{"memory_stats":{"usage":10,"limit":20}}`)
				default:
					t.Errorf("unexpected Docker request %s", r.URL)
					http.NotFound(w, r)
				}
			})
			u, ok, err := (UsageReader{Docker: d}).ReadContainer(t.Context(), tc.label, "target")
			if ok != tc.wantStats || (err != nil) != tc.listFails ||
				tc.wantStats && (u.ID != "match" || u.MemoryUsed != 10) {
				t.Errorf("ReadContainer = %+v, %v, %v; want stats %v and error %v", u, ok, err, tc.wantStats, tc.listFails)
			}
		})
	}
}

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
