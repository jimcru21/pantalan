package nodeinfo

import (
	"context"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// UsageReader is the service.UsageReader over Docker's Engine API: the
// container list, then one stats read of each running container of an
// App or a Database, through Docker.Stats and its cap on reads in flight.
type UsageReader struct {
	Docker interface {
		Summary(ctx context.Context) (DockerSummary, error)
		Stats(ctx context.Context, apiVersion string, ids []string) map[string]ContainerStats
	}
}

func (r UsageReader) ReadContainers(ctx context.Context) ([]service.ContainerUsage, error) {
	summary, err := r.Docker.Summary(ctx)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, c := range summary.Containers {
		if c.Running() && (c.Labels[domain.AppLabel] != "" || c.Labels[domain.DatabaseLabel] != "") {
			ids = append(ids, c.ID)
		}
	}
	stats := r.Docker.Stats(ctx, summary.APIVersion, ids)
	var out []service.ContainerUsage
	for _, c := range summary.Containers {
		s, ok := stats[c.ID]
		if !ok {
			continue
		}
		out = append(out, service.ContainerUsage{
			ID:             c.ID,
			App:            c.Labels[domain.AppLabel],
			Deployment:     c.Labels[domain.DeploymentLabel],
			Database:       c.Labels[domain.DatabaseLabel],
			CPUTotal:       s.CPUTotal,
			SystemCPUTotal: s.SystemCPUTotal,
			CPUs:           s.OnlineCPUs,
			MemoryUsed:     s.MemUsed,
			MemoryLimit:    s.MemLimit,
		})
	}
	return out, nil
}
