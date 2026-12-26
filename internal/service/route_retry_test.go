package service_test

import (
	"context"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

type routeRetryLink struct {
	service.NodeLink
	done     <-chan struct{}
	tries    chan []service.NodeDomain
	failures int
}

func (l *routeRetryLink) Done() <-chan struct{} { return l.done }

func (l *routeRetryLink) ServeDomains(_ context.Context, table []service.NodeDomain) error {
	l.tries <- table
	if l.failures > 0 {
		l.failures--
		return context.DeadlineExceeded
	}
	return nil
}

func TestServingRetriesTheCurrentRouteTableOnAConnectedNode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		store := &pollingUsageStore{nodes: []domain.Node{appNode}}
		nodes := service.NewNodeService(store, service.NodeAgentVersion{}, nil, nil)
		link := &routeRetryLink{done: ctx.Done(), tries: make(chan []service.NodeDomain, 6), failures: 2}
		if err := nodes.Connect(ctx, appNode.ID, "", appNode.ID, "", link); err != nil {
			t.Fatal(err)
		}
		log := slog.New(slog.DiscardHandler)
		serving := service.NewServing(service.ServingDeps{
			AppNodes: service.NewAppNodes(service.AppNodeDeps{Nodes: nodes}), Log: log,
		})
		go serving.RunRouteRetries(ctx)
		app := domain.App{ID: "shop", RateLimit: &domain.AppRateLimit{RequestsPerSecond: 2, Burst: 3},
			Domains: []domain.Domain{{Hostname: "shop.test", Enabled: true}}}
		serving.Restore(app, domain.Deployment{ID: "live", NodeID: appNode.ID, Upstream: "127.0.0.1:8080"})
		app.RateLimit = &domain.AppRateLimit{RequestsPerSecond: 2, Burst: 4}
		serving.Restore(app, domain.Deployment{ID: "live-2", NodeID: appNode.ID, Upstream: "127.0.0.1:8081"})
		time.Sleep(6 * time.Second)
		synctest.Wait()
		if len(link.tries) != 3 {
			t.Fatalf("got %d deliveries, want both failed deliveries and one retry without reconnecting", len(link.tries))
		}
		<-link.tries
		<-link.tries
		table := <-link.tries
		if len(table) != 1 || table[0].Upstream != "127.0.0.1:8081" || table[0].RateLimit == nil || table[0].RateLimit.Burst != 4 {
			t.Fatalf("retry delivered %+v, want the new upstream and burst 4", table)
		}
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if len(link.tries) != 0 {
			t.Fatal("an acknowledged route table was sent again")
		}
	})
}
