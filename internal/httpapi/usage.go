package httpapi

import (
	"net/http"
	"time"

	"github.com/pantalan/pantalan/internal/service"
)

// Usage is GET /api/v1/databases/{id}/usage?range=1h|24h|7d: a
// Database's Usage (see GLOSSARY.md) over the range, in groups of
// StepSeconds: 60 of a minute for 1h, 288 of 5 minutes for 24h, 336 of
// 30 minutes for 7d.
type Usage struct {
	Range       string `json:"range"`
	StepSeconds int    `json:"step_seconds"`
	// Buckets are every group, oldest first, the last one holding now.
	Buckets []UsageBucket `json:"buckets"`
	// Crashes are its Crashes (see GLOSSARY.md) in the range, oldest
	// first.
	Crashes []UsageCrash `json:"crashes"`
}

// UsageCrash is a Crash: when, and its exit code, or that it ran out of
// memory.
type UsageCrash struct {
	At string `json:"at"` // RFC 3339
	// ExitCode is null when Docker reported none.
	ExitCode    *int `json:"exit_code" tstype:"number | null,required"`
	OutOfMemory bool `json:"out_of_memory"`
}

// UsageBucket is one group. A measure is null when the group has no
// point with it: a gap, while it wasn't running, its read failed or
// Pantalan wasn't running.
type UsageBucket struct {
	At string `json:"at"` // RFC 3339: when the group starts
	// CPU is the CPUs used (1 is one whole CPU), averaged over the group.
	CPU *float64 `json:"cpu" tstype:"number | null,required"`
	// MemoryUsed and MemoryLimit are bytes, the highest in the group.
	// The limit is the container's, or the Node's memory without one.
	MemoryUsed  *uint64 `json:"memory_used" tstype:"number | null,required"`
	MemoryLimit *uint64 `json:"memory_limit" tstype:"number | null,required"`
}

// DatabaseUsage is GET /api/v1/databases/{id}/usage?range=…: a
// Database's Usage as Usage has it with its connections and data size in
// each group, the most connections its Size accepts, and its Crashes
// as Usage has them.
type DatabaseUsage struct {
	Range          string                `json:"range"`
	StepSeconds    int                   `json:"step_seconds"`
	Buckets        []DatabaseUsageBucket `json:"buckets"`
	MaxConnections int                   `json:"max_connections"`
	Crashes        []UsageCrash          `json:"crashes"`
}

// DatabaseUsageBucket is one group of a Database's: its Usage, the
// highest of its open connections and the last size of its data, in
// bytes. Both are null where its query failed.
type DatabaseUsageBucket struct {
	UsageBucket `tstype:",extends"`
	Connections *uint64 `json:"connections" tstype:"number | null,required"`
	DataBytes   *uint64 `json:"data_bytes" tstype:"number | null,required"`
}

// AppUsage is GET /api/v1/apps/{id}/usage?range=…: an App's Usage as
// Usage has it with its Traffic in each group, whether it has no memory
// Limit (its memory limit is then the Node's memory), its Deployments
// that went live in the range, newest first, and its Crashes as Usage
// has them.
type AppUsage struct {
	Range       string            `json:"range"`
	StepSeconds int               `json:"step_seconds"`
	Buckets     []AppUsageBucket  `json:"buckets"`
	NoLimit     bool              `json:"no_limit"`
	Deployments []UsageDeployment `json:"deployments"`
	Crashes     []UsageCrash      `json:"crashes"`
}

// AppUsageBucket is one group of an App's: its Usage, and its Traffic
// (see GLOSSARY.md) as the proxy counted it, across all its Domains.
// Traffic is null for a group in which the App had no Domain routed.
type AppUsageBucket struct {
	UsageBucket `tstype:",extends"`
	// Requests and Errors (answered 5xx, the proxy's own 502 when the
	// App can't be reached too) are summed over the group.
	Requests *uint64 `json:"requests" tstype:"number | null,required"`
	Errors   *uint64 `json:"errors" tstype:"number | null,required"`
	// P95Ms is the p95 time until the App started answering, in ms,
	// the highest of the group's minutes; null with no request.
	P95Ms *int64 `json:"p95_ms" tstype:"number | null,required"`
}

// UsageDeployment is a Deployment that went live: its commit, or for an
// Image App the digest it pulled, and when.
type UsageDeployment struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
	LiveAt   string `json:"live_at"` // RFC 3339
}

// NodeUsage is GET /api/v1/node/usage?range=…: the Node's Usage, in
// groups as Usage has them.
type NodeUsage struct {
	Range       string            `json:"range"`
	StepSeconds int               `json:"step_seconds"`
	Buckets     []NodeUsageBucket `json:"buckets"`
}

// NodeUsageBucket is one group of the Node's. A measure is null, and
// Disks empty, when the group has no point: a gap.
type NodeUsageBucket struct {
	At string `json:"at"` // RFC 3339: when the group starts
	// CPU is the busy share of all the Node's CPUs (1 is all of them),
	// averaged over the group.
	CPU *float64 `json:"cpu" tstype:"number | null,required"`
	// MemoryUsed and MemoryTotal are bytes, the highest in the group.
	MemoryUsed  *uint64 `json:"memory_used" tstype:"number | null,required"`
	MemoryTotal *uint64 `json:"memory_total" tstype:"number | null,required"`
	// Load1 is the 1-minute load, averaged over the group.
	Load1 *float64 `json:"load1" tstype:"number | null,required"`
	// Disks are those the Node health panel shows, by path, each the
	// highest in the group.
	Disks []UsageDisk `json:"disks"`
}

// UsageDisk is one Node disk's used and total bytes.
type UsageDisk struct {
	Path  string `json:"path"`
	Used  uint64 `json:"used"`
	Total uint64 `json:"total"`
}

func usageOf(u service.Usage) Usage {
	out := Usage{Range: u.Range.Name, StepSeconds: int(u.Range.Step / time.Second), Buckets: make([]UsageBucket, len(u.Buckets)), Crashes: make([]UsageCrash, len(u.Crashes))}
	for i, b := range u.Buckets {
		out.Buckets[i] = UsageBucket{At: b.At.UTC().Format(time.RFC3339), CPU: b.CPU, MemoryUsed: b.MemoryUsed, MemoryLimit: b.MemoryLimit}
	}
	for i, c := range u.Crashes {
		out.Crashes[i] = UsageCrash{At: c.At.UTC().Format(time.RFC3339), ExitCode: c.ExitCode, OutOfMemory: c.OutOfMemory}
	}
	return out
}

func (h *handler) appUsage(w http.ResponseWriter, r *http.Request) {
	u, err := h.deps.Usage.App(r.Context(), r.PathValue("id"), r.URL.Query().Get("range"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	usage := usageOf(u.Usage)
	out := AppUsage{Range: usage.Range, StepSeconds: usage.StepSeconds, Buckets: make([]AppUsageBucket, len(usage.Buckets)), NoLimit: u.NoLimit, Deployments: make([]UsageDeployment, len(u.Deployments)), Crashes: usage.Crashes}
	for i, b := range u.Buckets {
		out.Buckets[i] = AppUsageBucket{UsageBucket: usage.Buckets[i], Requests: b.Requests, Errors: b.Errors}
		if b.P95 != nil {
			out.Buckets[i].P95Ms = new(b.P95.Milliseconds())
		}
	}
	for i, d := range u.Deployments {
		out.Deployments[i] = UsageDeployment{ID: d.ID, Revision: d.Commit, LiveAt: d.FinishedAt.UTC().Format(time.RFC3339)}
	}
	h.writeJSON(w, http.StatusOK, out)
}

func (h *handler) nodeUsage(w http.ResponseWriter, r *http.Request) {
	u, err := h.deps.Usage.Node(r.Context(), r.URL.Query().Get("range"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	out := NodeUsage{Range: u.Range.Name, StepSeconds: int(u.Range.Step / time.Second), Buckets: make([]NodeUsageBucket, len(u.Buckets))}
	for i, b := range u.Buckets {
		out.Buckets[i] = NodeUsageBucket{At: b.At.UTC().Format(time.RFC3339), CPU: b.CPU, MemoryUsed: b.MemoryUsed, MemoryTotal: b.MemoryLimit, Load1: b.Load, Disks: make([]UsageDisk, len(b.Disks))}
		for j, d := range b.Disks {
			out.Buckets[i].Disks[j] = UsageDisk(d)
		}
	}
	h.writeJSON(w, http.StatusOK, out)
}

func (h *handler) databaseUsage(w http.ResponseWriter, r *http.Request) {
	u, err := h.deps.Usage.Database(r.Context(), r.PathValue("id"), r.URL.Query().Get("range"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	usage := usageOf(u.Usage)
	out := DatabaseUsage{Range: usage.Range, StepSeconds: usage.StepSeconds, Buckets: make([]DatabaseUsageBucket, len(usage.Buckets)), MaxConnections: u.MaxConnections, Crashes: usage.Crashes}
	for i, b := range u.Buckets {
		out.Buckets[i] = DatabaseUsageBucket{UsageBucket: usage.Buckets[i], Connections: b.Connections, DataBytes: b.DataBytes}
	}
	h.writeJSON(w, http.StatusOK, out)
}
