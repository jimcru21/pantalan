package nodeinfo

import (
	"context"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/service"
)

// AgentReader reads an added Node for its Node agent as the first Node is
// read: its Usage over the last minute, its Docker's version, the Node as
// its status is judged, its latest CPU and its Public IP. It reads Docker's summary at
// most once every StatusDockerEvery, as the first Node's status check
// does: each read is several Engine API calls, and Pantalan reads the
// Node every few seconds.
type AgentReader struct {
	Host   interface{ Snapshot() Snapshot }
	Docker interface {
		Summary(ctx context.Context) (DockerSummary, error)
		Stats(ctx context.Context, apiVersion string, ids []string) map[string]ContainerStats
	}
	// PublicIP finds the Node's Public IP (publicip.Resolver); nil reads
	// none.
	PublicIP interface{ IP() string }
	Now      func() time.Time

	mu      sync.Mutex
	readAt  time.Time // zero before the first read
	summary DockerSummary
	err     error
}

// Read is what the Node agent answers Pantalan's reading with.
func (a *AgentReader) Read(ctx context.Context) service.NodeAgentReading {
	var out service.NodeAgentReading
	now := a.Now()
	if u, ok := (UsageReader{Host: a.Host, Docker: minuteSummary{a}}).ReadNode(ctx, now.Add(-time.Minute), now); ok {
		out.Usage = &u
	}
	summary, err := a.Summary(ctx)
	if err == nil {
		out.DockerVersion = summary.Info.ServerVersion
	}
	host := a.Host.Snapshot()
	out.Node = StatusReading(host, summary, err)
	if latest, ok := host.Latest(); ok && latest.HasCPU {
		out.CPU = new(latest.CPUPercent / 100)
	}
	if a.PublicIP != nil {
		out.PublicIP = a.PublicIP.IP()
	}
	return out
}

// DockerVersion reads Docker's version now, not from the summary read
// last: after Docker's upgrade.
func (a *AgentReader) DockerVersion(ctx context.Context) (string, error) {
	a.mu.Lock()
	a.readAt = time.Time{}
	a.mu.Unlock()
	summary, err := a.Summary(ctx)
	return summary.Info.ServerVersion, err
}

// Summary is Docker's summary, read again once StatusDockerEvery has
// passed since the last read.
func (a *AgentReader) Summary(ctx context.Context) (DockerSummary, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if now := a.Now(); a.readAt.IsZero() || now.Sub(a.readAt) >= StatusDockerEvery {
		a.summary, a.err = a.Docker.Summary(ctx)
		a.readAt = now
	}
	return a.summary, a.err
}

// minuteSummary is the Docker of a's Usage read: a's summary, and
// Docker's stats.
type minuteSummary struct{ a *AgentReader }

func (m minuteSummary) Summary(ctx context.Context) (DockerSummary, error) { return m.a.Summary(ctx) }

func (m minuteSummary) Stats(ctx context.Context, apiVersion string, ids []string) map[string]ContainerStats {
	return m.a.Docker.Stats(ctx, apiVersion, ids)
}
