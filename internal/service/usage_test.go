package service_test

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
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
			link := &pollingUsageLink{done: ctx.Done()}
			if n.ID != appNode.ID {
				link.stallRead = waitForReadTimeout
			}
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
				if id != appNode.ID {
					return service.NodeDocker{Usage: pollingUsageReader{stall: waitForReadTimeout}}, nil
				}
				return service.NodeDocker{Runtime: pollingUsageRuntime{}, Usage: pollingUsageReader{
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

func TestUsageSharesOneCapAcrossMultipleWavesWithoutPhasingHealthyReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		store := &pollingUsageStore{
			nodes:     []domain.Node{firstNode, appNode},
			databases: []domain.Database{{ID: "healthy-db", Engine: domain.EnginePostgreSQL}},
			points:    make(chan []service.UsagePoint),
		}
		var mu sync.Mutex
		var calls, inFlight, peak int
		stall := func(ctx context.Context) error {
			mu.Lock()
			calls++
			inFlight++
			peak = max(peak, inFlight)
			mu.Unlock()
			err := waitForReadTimeout(ctx)
			mu.Lock()
			inFlight--
			mu.Unlock()
			return err
		}

		const stalledNodes = 25
		for i := range stalledNodes {
			store.nodes = append(store.nodes, domain.Node{ID: fmt.Sprintf("stall-%d", i), Role: domain.NodeRoleApp})
		}
		nodes := service.NewNodeService(store, nil, service.NodeAgentVersion{}, nil, nil)
		for _, n := range store.nodes[1:] {
			link := &pollingUsageLink{done: ctx.Done()}
			if n.ID == appNode.ID {
				link.traffic = map[string]service.Traffic{"down-app": {Requests: 2, Errors: 2}}
			} else {
				link.stallRead, link.stallTraffic = stall, stall
			}
			if err := nodes.Connect(ctx, n.ID, n.ID, "", link); err != nil {
				t.Fatal(err)
			}
		}

		queried := make(chan struct{}, 1)
		local := pollingUsageReader{}
		usage := service.NewUsageService(service.UsageDeps{
			Points: store, Reader: local, Nodes: nodes, Deployments: store, Databases: store,
			Log: slog.New(slog.DiscardHandler), Now: time.Now,
		})
		usage.UseAppNodes(service.NewAppNodes(service.AppNodeDeps{
			Nodes: nodes, Docker: service.NodeDocker{Usage: local}, Router: pollingUsageRouter{},
			AddedDocker: func(id string) (service.NodeDocker, error) {
				if id != appNode.ID {
					return service.NodeDocker{Usage: pollingUsageReader{stall: stall}}, nil
				}
				return service.NodeDocker{
					Runtime: pollingUsageRuntime{queried: queried},
					Usage: pollingUsageReader{containers: []service.ContainerUsage{
						{ID: "healthy-db", Database: "healthy-db", MemoryUsed: 75},
					}},
				}, nil
			},
		}))
		ticks := make(chan time.Time)
		go usage.Run(ctx, ticks)
		start := time.Now()
		minute := start.Truncate(time.Minute)
		ticks <- minute
		synctest.Wait()
		if len(queried) != 1 || time.Since(start) != 0 {
			t.Error("healthy Database query waited for another Node's Traffic, containers or host Usage")
		}

		bySubject := map[string]service.UsagePoint{}
		for _, p := range <-store.points {
			if p.At != minute {
				t.Errorf("%s: saved point at %s, want %s", p.Subject, p.At, minute)
			}
			bySubject[p.Subject] = p
		}
		// 75 stalled calls at 8 per wave still need 10 waves; doing
		// each kind in isolation takes 12.
		if elapsed := time.Since(start); elapsed != 100*time.Second || calls != 3*stalledNodes || peak != 8 {
			t.Errorf("sampling took %s with %d stalled calls and %d in flight, want 100s, 75 and 8", elapsed, calls, peak)
		}
		if p := bySubject["healthy-db"]; p.Connections == nil || *p.Connections != 7 {
			t.Errorf("healthy Database lost its query result: %+v", p)
		}
		if p := bySubject[appNode.ID]; p.MemoryUsed == nil || *p.MemoryUsed != 25 {
			t.Errorf("healthy Node lost its host Usage: %+v", p)
		}
		if p := bySubject["down-app"]; p.Traffic == nil || p.Traffic.Errors != 2 || p.MemoryUsed != nil {
			t.Errorf("App lost its Traffic-only point: %+v", p)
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

func waitForReadTimeout(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

type pollingUsageLink struct {
	service.NodeLink
	done                    <-chan struct{}
	stallRead, stallTraffic func(context.Context) error
	traffic                 map[string]service.Traffic
}

func (l *pollingUsageLink) Done() <-chan struct{} { return l.done }
func (l *pollingUsageLink) Read(ctx context.Context) (service.NodeAgentReading, error) {
	if l.stallRead != nil {
		return service.NodeAgentReading{}, l.stallRead(ctx)
	}
	return service.NodeAgentReading{Usage: &service.NodeUsage{MemoryUsed: 25}}, nil
}
func (l *pollingUsageLink) TakeTraffic(ctx context.Context) (map[string]service.Traffic, error) {
	if l.stallTraffic != nil {
		return nil, l.stallTraffic(ctx)
	}
	return l.traffic, nil
}

type pollingUsageReader struct {
	service.UsageReader
	containers []service.ContainerUsage
	stall      func(context.Context) error
}

func (r pollingUsageReader) ReadContainers(ctx context.Context) ([]service.ContainerUsage, error) {
	if r.stall != nil {
		return nil, r.stall(ctx)
	}
	return r.containers, nil
}
func (pollingUsageReader) ReadNode(context.Context, time.Time, time.Time) (service.NodeUsage, bool) {
	return service.NodeUsage{MemoryUsed: 25}, true
}

type pollingUsageRuntime struct {
	service.Runtime
	slow    bool
	queried chan<- struct{}
}

func (r pollingUsageRuntime) Exec(ctx context.Context, _ string, _ []string) (int, string, error) {
	if r.queried != nil {
		r.queried <- struct{}{}
	}
	if r.slow {
		return -1, "", waitForReadTimeout(ctx)
	}
	return 0, "7 500\n", nil
}

type pollingUsageRouter struct{ service.Router }

func (pollingUsageRouter) TakeTraffic() map[string]service.Traffic { return nil }
