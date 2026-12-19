package service_test

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

func TestUsageRecordsHealthySubjectsBeforeTheNextMinuteWithSixStalledDatabases(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		store := &pollingUsageStore{
			nodes: []domain.Node{firstNode, appNode,
				{ID: "slow-a", Role: domain.NodeRoleApp}, {ID: "slow-b", Role: domain.NodeRoleApp}},
			points: make(chan []service.UsagePoint),
		}
		var localContainers []service.ContainerUsage
		for i := range 6 {
			id := fmt.Sprintf("slow-db-%d", i)
			store.databases = append(store.databases, domain.Database{ID: id, Engine: domain.EnginePostgreSQL})
			localContainers = append(localContainers, service.ContainerUsage{ID: id, Database: id, MemoryUsed: 50, MemoryLimit: 100})
		}
		store.databases = append(store.databases, domain.Database{ID: "healthy-db", Engine: domain.EnginePostgreSQL})
		nodes := service.NewNodeService(store, nil, service.NodeAgentVersion{}, nil, nil)
		for _, n := range store.nodes[1:] {
			link := &pollingUsageLink{done: ctx.Done(), slow: n.ID != appNode.ID}
			if err := nodes.Connect(ctx, n.ID, n.ID, "", link); err != nil {
				t.Fatal(err)
			}
		}
		local := pollingUsageReader{containers: localContainers}
		usage := service.NewUsageService(service.UsageDeps{
			Points: store, Reader: local, Nodes: nodes, Deployments: store, Databases: store,
			Log: slog.New(slog.DiscardHandler), Now: time.Now,
		})
		usage.UseAppNodes(service.NewAppNodes(service.AppNodeDeps{
			Nodes:  nodes,
			Docker: service.NodeDocker{Runtime: pollingUsageRuntime{slow: true}, Usage: local},
			Router: pollingUsageRouter{},
			AddedDocker: func(id string) (service.NodeDocker, error) {
				return service.NodeDocker{Runtime: pollingUsageRuntime{}, Usage: pollingUsageReader{
					slow:       id != appNode.ID,
					containers: []service.ContainerUsage{{ID: "healthy-db", Database: "healthy-db", MemoryUsed: 75, MemoryLimit: 100}},
				}}, nil
			},
		}))
		ticks := make(chan time.Time)
		go usage.Run(ctx, ticks)
		start := time.Now()
		minute := start.Truncate(time.Minute)
		ticks <- minute
		points := <-store.points
		if elapsed := time.Since(start); elapsed > 30*time.Second {
			t.Errorf("recording took %s, want at most 30s: one timeout each for Node containers, Database queries, and Node Usage", elapsed)
		}
		bySubject := make(map[string]service.UsagePoint, len(points))
		for _, p := range points {
			if p.At != minute {
				t.Errorf("%s point at %s, want %s", p.Subject, p.At, minute)
			}
			bySubject[p.Subject] = p
		}
		for _, node := range []domain.Node{firstNode, appNode} {
			if p := bySubject[node.ID]; p.MemoryUsed == nil || *p.MemoryUsed != 25 {
				t.Errorf("healthy Node %s lost its minute: %+v", node.ID, p)
			}
		}
		for _, node := range store.nodes[2:] {
			if p, ok := bySubject[node.ID]; ok {
				t.Errorf("stalled Node %s got a point: %+v", node.ID, p)
			}
		}
		for _, db := range store.databases[:6] {
			if p := bySubject[db.ID]; p.MemoryUsed == nil || *p.MemoryUsed != 50 || p.MemoryLimit == nil || *p.MemoryLimit != 100 || p.Connections != nil || p.DataBytes != nil {
				t.Errorf("stalled Database %s = %+v, want container memory only", db.ID, p)
			}
		}
		if p := bySubject["healthy-db"]; p.MemoryUsed == nil || *p.MemoryUsed != 75 || p.Connections == nil || *p.Connections != 7 || p.DataBytes == nil || *p.DataBytes != 500 {
			t.Errorf("healthy Database = %+v, want memory, connections and data size", p)
		}
	})
}

type pollingUsageStore struct {
	service.NodeRepository
	service.DatabaseRepository
	service.DeploymentRepository
	service.UsageRepository
	nodes     []domain.Node
	databases []domain.Database
	points    chan []service.UsagePoint
}

func (s *pollingUsageStore) ListNodes(context.Context) ([]domain.Node, error) { return s.nodes, nil }
func (s *pollingUsageStore) GetNode(_ context.Context, id string) (domain.Node, error) {
	for _, n := range s.nodes {
		if n.ID == id {
			return n, nil
		}
	}
	return domain.Node{}, domain.ErrNotFound
}
func (*pollingUsageStore) SetNodeHostname(context.Context, string, string) error { return nil }
func (s *pollingUsageStore) ListDatabases(context.Context) ([]domain.Database, error) {
	return s.databases, nil
}
func (*pollingUsageStore) LiveDeployments(context.Context) ([]domain.Deployment, error) {
	return nil, nil
}
func (*pollingUsageStore) DeleteUsagePointsBefore(context.Context, time.Time) error { return nil }
func (*pollingUsageStore) DeleteCrashesBefore(context.Context, time.Time) error     { return nil }
func (s *pollingUsageStore) AddUsagePoints(_ context.Context, points []service.UsagePoint) error {
	s.points <- points
	return nil
}

type pollingUsageLink struct {
	service.NodeLink
	done <-chan struct{}
	slow bool
}

func (l *pollingUsageLink) Done() <-chan struct{} { return l.done }
func (l *pollingUsageLink) Read(ctx context.Context) (service.NodeAgentReading, error) {
	if l.slow {
		<-ctx.Done()
		return service.NodeAgentReading{}, ctx.Err()
	}
	return service.NodeAgentReading{Usage: &service.NodeUsage{MemoryUsed: 25}}, nil
}
func (*pollingUsageLink) TakeTraffic(context.Context) (map[string]service.Traffic, error) {
	return nil, nil
}

type pollingUsageReader struct {
	service.UsageReader
	containers []service.ContainerUsage
	slow       bool
}

func (r pollingUsageReader) ReadContainers(ctx context.Context) ([]service.ContainerUsage, error) {
	if r.slow {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return r.containers, nil
}
func (pollingUsageReader) ReadNode(context.Context, time.Time, time.Time) (service.NodeUsage, bool) {
	return service.NodeUsage{MemoryUsed: 25}, true
}

type pollingUsageRuntime struct {
	service.Runtime
	slow bool
}

func (r pollingUsageRuntime) Exec(ctx context.Context, _ string, _ []string) (int, string, error) {
	if r.slow {
		<-ctx.Done()
		return -1, "", ctx.Err()
	}
	return 0, "7 500\n", nil
}

type pollingUsageRouter struct{ service.Router }

func (pollingUsageRouter) TakeTraffic() map[string]service.Traffic { return nil }
