package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/pantalan"
)

// What a change of one App does to the first Node's routes doesn't hang
// on reading the others: while the Apps can't be listed, it is routed
// right all the same, and the other Apps stay served.

// listedApps is the store, counting each time the Apps are listed, and
// failing it while unlisted.
type listedApps struct {
	pantalan.Store
	unlisted atomic.Bool
	lists    atomic.Int64
}

func (l *listedApps) ListApps(ctx context.Context) ([]domain.App, error) {
	l.lists.Add(1)
	if l.unlisted.Load() {
		return nil, errors.New("disk I/O error")
	}
	return l.Store.ListApps(ctx)
}

// onListedApps runs Pantalan on a store whose Apps can be made unlisted.
func (s *seam) onListedApps() *listedApps {
	s.t.Helper()
	store := &listedApps{Store: s.edges.Store}
	s.edges.Store = store
	s.restart()
	return store
}

// withUnlistedApps has shop and blog live on the first Node, shop at
// www.shop.test too, with the Apps unlisted from then on. It returns
// shop and blog's upstream.
func withUnlistedApps(t *testing.T) (s *seam, store *listedApps, shop, blogUp string) {
	t.Helper()
	s = newSeam(t)
	store = s.onListedApps()
	shop = s.createApp("shop")
	s.mustAddDomain(shop, "www.shop.test")
	s.deploy(shop, "")
	blog := s.createApp("blog")
	live := s.deploy(blog, "")
	s.runQueued()
	store.unlisted.Store(true)
	return s, store, shop, s.upstreamOf(blog, live)
}

func TestAnAppGoesLiveOnItsDomainsWhileTheAppsCantBeListed(t *testing.T) {
	s, _, shop, blogUp := withUnlistedApps(t)

	next := s.deploy(shop, "")
	s.runQueued()

	up := s.upstreamOf(shop, next)
	s.wantRoutes("after a go-live", map[string]string{"shop.example.test": up, "www.shop.test": up, "blog.example.test": blogUp})
}

func TestADomainRemovedOrTurnedOffIsNoLongerServedWhileTheAppsCantBeListed(t *testing.T) {
	s, _, shop, blogUp := withUnlistedApps(t)
	shopUp := s.router.table()["shop.example.test"]

	if got := s.removeDomain(shop, "www.shop.test"); got.status != http.StatusOK {
		t.Fatalf("remove www.shop.test = %d %q, want 200", got.status, got.body)
	}
	s.wantRoutes("after removing a Domain", map[string]string{"shop.example.test": shopUp, "blog.example.test": blogUp})

	if got := s.setEnabled(shop, "shop.example.test", false); got.status != http.StatusOK {
		t.Fatalf("turn shop.example.test off = %d %q, want 200", got.status, got.body)
	}
	s.wantRoutes("after turning a Domain off", map[string]string{"blog.example.test": blogUp})
}

func TestADeletedAppIsNoLongerServedWhileTheAppsCantBeListed(t *testing.T) {
	s, _, shop, blogUp := withUnlistedApps(t)

	if got := s.do(http.MethodDelete, "/api/v1/apps/"+shop, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("delete shop = %d %q, want 204", got.status, got.body)
	}

	s.wantRoutes("after deleting shop", map[string]string{"blog.example.test": blogUp})
}

func TestAStartListsTheAppsNoMoreOftenForMoreLiveApps(t *testing.T) {
	s := newSeam(t)
	store := s.onListedApps()
	s.liveApp("one")
	startLists := func() int64 {
		before := store.lists.Load()
		s.restart()
		return store.lists.Load() - before
	}
	forOne := startLists()

	s.liveApp("two")
	s.liveApp("three")

	if forThree := startLists(); forThree != forOne {
		t.Errorf("a start with 3 live Apps listed the Apps %d times, one with 1 listed them %d times: want the same", forThree, forOne)
	}
	if routes := s.router.table(); len(routes) != 3 {
		t.Errorf("routes after the start = %v, want the 3 Apps'", routes)
	}
}

// A hostname an App gave up while the Apps couldn't be listed is free to
// be the Dashboard's: no later change of an App's takes its route along.
func TestAHostnameRemovedWhileTheAppsCantBeListedStaysTheDashboardsOnceItIs(t *testing.T) {
	s, store, shop, blogUp := withUnlistedApps(t)
	if got := s.removeDomain(shop, "www.shop.test"); got.status != http.StatusOK {
		t.Fatalf("remove www.shop.test = %d %q, want 200", got.status, got.body)
	}
	store.unlisted.Store(false)
	if got := s.setDashboardDomain("www.shop.test"); got.status != http.StatusOK {
		t.Fatalf("set the Dashboard Domain = %d %q, want 200", got.status, got.body)
	}

	next := s.deploy(shop, "")
	s.runQueued()

	s.wantRoutes("after shop went live again", map[string]string{"www.shop.test": "dashboard", "shop.example.test": s.upstreamOf(shop, next), "blog.example.test": blogUp})
}
