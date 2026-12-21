package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

// An App's state, as every App response carries it: worked out from its
// Deployments and whether the Admin stopped it.

// heldDeploy starts a Deployment of the App and holds it building until
// the test ends.
func (s *seam) heldDeploy(app string) {
	s.t.Helper()
	builds := s.builder.hold()
	s.deploy(app, "")
	s.runQueuedInBackground()
	s.t.Cleanup(builds.finish) // before runQueuedInBackground's wait
	builds.started(s.t)
}

func TestAnAppsStateFollowsItsDeploymentsAndWhetherItIsStopped(t *testing.T) {
	for _, tc := range []struct {
		desc  string
		scene func(s *seam) string // returns the App's ID
		want  string
	}{
		{"never deployed", func(s *seam) string { return s.createApp("shop") }, "not_deployed"},
		{"equal timestamps choose the greatest Deployment ID", func(s *seam) string {
			app := s.createApp("shop")
			at := s.clock.Now()
			for _, dep := range []domain.Deployment{
				{ID: "z", AppID: app, CreatedAt: at, Status: domain.DeploymentFailed},
				{ID: "a", AppID: app, CreatedAt: at, Status: domain.DeploymentQueued},
			} {
				if err := s.store.SaveDeployment(s.t.Context(), dep); err != nil {
					s.t.Fatal(err)
				}
			}
			return app
		}, "failed"},
		{"first Deployment queued", func(s *seam) string {
			app := s.createApp("shop")
			s.deploy(app, "")
			return app
		}, "deploying"},
		{"first Deployment building", func(s *seam) string {
			app := s.createApp("shop")
			s.heldDeploy(app)
			return app
		}, "deploying"},
		{"first Deployment failed", func(s *seam) string {
			app := s.createApp("shop")
			s.builder.fail("compile error")
			s.deploy(app, "")
			s.runQueued()
			return app
		}, "failed"},
		{"live", func(s *seam) string {
			app, _ := s.liveApp("shop")
			return app
		}, "running"},
		{"live and stopped", func(s *seam) string {
			app, _ := s.liveApp("shop")
			s.appAction(app, "stop")
			return app
		}, "stopped"},
		{"live with a newer Deployment failed", func(s *seam) string {
			app, _ := s.liveApp("shop")
			s.builder.fail("compile error")
			s.deploy(app, "")
			s.runQueued()
			return app
		}, "running"},
		{"live with a newer Deployment building", func(s *seam) string {
			app, _ := s.liveApp("shop")
			s.heldDeploy(app)
			return app
		}, "running"},
		{"stopped with a newer Deployment building", func(s *seam) string {
			app, _ := s.liveApp("shop")
			s.appAction(app, "stop")
			s.heldDeploy(app)
			return app
		}, "stopped"},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			s := newSeam(t)
			app := tc.scene(s)

			before := s.deploymentReads.historyReads.Load()
			if got := s.get("/api/v1/apps/"+app, withToken(adminToken)); field(t, got, "state") != tc.want {
				t.Errorf("GET the App = %q, want state %s", got.body, tc.want)
			}
			if s.deploymentReads.historyReads.Load() != before {
				t.Error("GET the App read its full Deployment history")
			}
			listed := s.listApps(withToken(adminToken))
			if len(listed) != 1 || listed[0].State != tc.want {
				t.Errorf("GET /api/v1/apps = %+v, want the App with state %s", listed, tc.want)
			}
		})
	}
}

func TestAppPollingReportsDeploymentReadErrors(t *testing.T) {
	s := newSeam(t)
	app, _ := s.liveApp("shop")
	s.deploymentReads.failPolling.Store(true)
	for _, suffix := range []string{"", "/stats"} {
		if got := s.get("/api/v1/apps/"+app+suffix, withToken(adminToken)); got.status != http.StatusInternalServerError {
			t.Errorf("GET App%s with Deployment storage down = %d %q, want 500", suffix, got.status, got.body)
		}
	}
}

func TestNoAppResponseCarriesItsRunState(t *testing.T) {
	s := newSeam(t)
	app, _ := s.liveApp("shop")

	for desc, got := range map[string]response{
		"GET the App":  s.get("/api/v1/apps/"+app, withToken(adminToken)),
		"GET the list": s.get("/api/v1/apps", withToken(adminToken)),
		"POST stop":    s.appAction(app, "stop"),
		"POST start":   s.appAction(app, "start"),
	} {
		if strings.Contains(got.body, "run_state") {
			t.Errorf("%s = %q, want no run_state: state says it", desc, got.body)
		}
	}
}

// countedDeployments is the store as the Deployer reads Deployments
// through it, counting every read.
type countedDeployments struct {
	*sqlite.Store
	reads            atomic.Int64
	historyReads     atomic.Int64
	failPolling      atomic.Bool
	failFirstNodeGet atomic.Bool
	// afterProjectRead, when set, runs once, just after the next Project
	// read: a test's way in to a request under way.
	afterProjectRead atomic.Pointer[func()]
	beforeLatestRead atomic.Pointer[func()]
	afterLatestRead  atomic.Pointer[func()]
	beforeRetireSave atomic.Pointer[func()]
	refuseMoveCommit atomic.Pointer[func() error]
}

func (c *countedDeployments) GetNode(ctx context.Context, id string) (domain.Node, error) {
	if id == domain.FirstNodeID && c.failFirstNodeGet.Load() {
		return domain.Node{}, errors.New("first Node lookup unavailable")
	}
	return c.Store.GetNode(ctx, id)
}

func (c *countedDeployments) GetProject(ctx context.Context, id string) (domain.Project, error) {
	p, err := c.Store.GetProject(ctx, id)
	if f := c.afterProjectRead.Swap(nil); f != nil {
		(*f)()
	}
	return p, err
}

func (c *countedDeployments) GetDeployment(ctx context.Context, id string) (domain.Deployment, error) {
	c.reads.Add(1)
	return c.Store.GetDeployment(ctx, id)
}

func (c *countedDeployments) ListDeployments(ctx context.Context, appID string) ([]domain.Deployment, error) {
	c.reads.Add(1)
	c.historyReads.Add(1)
	return c.Store.ListDeployments(ctx, appID)
}

func (c *countedDeployments) DeploymentState(ctx context.Context, appID string) (domain.DeploymentStatus, bool, error) {
	c.reads.Add(1)
	if c.failPolling.Load() {
		return "", false, errors.New("deployment storage unavailable")
	}
	return c.Store.DeploymentState(ctx, appID)
}

func (c *countedDeployments) LatestDeployments(ctx context.Context) (map[string]domain.AppDeploymentFacts, error) {
	c.reads.Add(1)
	if c.failPolling.Load() {
		return nil, errors.New("deployment storage unavailable")
	}
	if f := c.beforeLatestRead.Swap(nil); f != nil {
		(*f)()
	}
	facts, err := c.Store.LatestDeployments(ctx)
	if f := c.afterLatestRead.Swap(nil); f != nil {
		(*f)()
	}
	return facts, err
}

func (c *countedDeployments) LiveDeployments(ctx context.Context) ([]domain.Deployment, error) {
	c.reads.Add(1)
	return c.Store.LiveDeployments(ctx)
}

func (c *countedDeployments) LiveDeployment(ctx context.Context, appID string) (domain.Deployment, error) {
	c.reads.Add(1)
	if c.failPolling.Load() {
		return domain.Deployment{}, errors.New("deployment storage unavailable")
	}
	return c.Store.LiveDeployment(ctx, appID)
}

func TestListingAppsReadsDeploymentsNoMoreOftenForMoreApps(t *testing.T) {
	s := newSeam(t)
	s.liveApp("one")
	listReads := func() int64 {
		before := s.deploymentReads.reads.Load()
		s.listApps(withToken(adminToken))
		return s.deploymentReads.reads.Load() - before
	}
	forOne := listReads()

	s.liveApp("two")
	failed := s.createApp("three")
	s.builder.fail("compile error")
	s.deploy(failed, "")
	s.runQueued()

	if forThree := listReads(); forThree != forOne {
		t.Errorf("listing 3 Apps read Deployments %d times, listing 1 read them %d times: want the same", forThree, forOne)
	}
}

func TestListingAppsReportsDeploymentReadErrors(t *testing.T) {
	s := newSeam(t)
	s.createApp("shop")
	s.deploymentReads.failPolling.Store(true)
	if got := s.get("/api/v1/apps", withToken(adminToken)); got.status != http.StatusInternalServerError {
		t.Errorf("GET /api/v1/apps with Deployment storage down = %d %q, want 500", got.status, got.body)
	}
}

func TestListingAppsKeepsNewestAndLivePresenceTogether(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	id := s.deploy(app, "")
	// A first Deployment can be queued with no live Deployment, or live
	// with a live Deployment. Queued and running together is impossible.
	transition := func() {
		dep, err := s.store.GetDeployment(t.Context(), id)
		if err == nil {
			dep.Status = domain.DeploymentLive
			err = s.store.SaveDeployment(t.Context(), dep)
		}
		if err != nil {
			t.Errorf("make the first Deployment live: %v", err)
		}
	}
	s.deploymentReads.afterLatestRead.Store(&transition)
	check := func(apps []listedApp, after bool) {
		t.Helper()
		if len(apps) != 1 || apps[0].ID != app || apps[0].LatestDeployment == nil || apps[0].LatestDeployment.ID != id {
			t.Fatalf("GET /api/v1/apps = %+v, want the App and its first Deployment", apps)
		}
		a := apps[0]
		status := a.LatestDeployment.Status
		if status == "live" && a.State == "running" || !after && status == "queued" && a.State == "deploying" {
			return
		}
		t.Errorf("GET /api/v1/apps during/after first go-live (after=%t) = %s/%s", after, status, a.State)
	}
	check(s.listApps(withToken(adminToken)), false)
	check(s.listApps(withToken(adminToken)), true)
}

func TestListingAppsDoesNotPairAReplacementWithTheOldStoppedState(t *testing.T) {
	s := newSeam(t)
	app, _ := s.liveApp("shop")
	s.appAction(app, "stop")
	s.clock.advance(time.Second)
	replacement := s.deploy(app, "")
	transition := s.runQueued
	s.deploymentReads.beforeLatestRead.Store(&transition)

	got := s.listApps(withToken(adminToken))
	if len(got) != 1 || got[0].LatestDeployment == nil {
		t.Fatalf("GET during replacement = %+v, want the App and its newest Deployment", got)
	}
	a, latest := got[0], got[0].LatestDeployment
	if latest.ID != replacement ||
		!(latest.Status == "queued" && a.State == "stopped" ||
			latest.Status == "live" && a.State == "running") {
		t.Errorf("GET during replacement = %s/%s/%s; want queued/stopped or live/running for %s", latest.ID, latest.Status, a.State, replacement)
	}
}

func TestListingAppsDoesNotReadFinishedHistory(t *testing.T) {
	s := newSeam(t)
	app, _ := s.liveApp("shop")
	s.appAction(app, "stop")
	live, err := s.store.LiveDeployment(t.Context(), app)
	if err != nil {
		t.Fatal(err)
	}
	at := live.CreatedAt.Add(time.Second)
	if err := s.store.SaveDeployment(t.Context(), domain.Deployment{
		ID: "z-newest", AppID: app, CreatedAt: at, Status: domain.DeploymentFailed,
	}); err != nil {
		t.Fatal(err)
	}
	list := func() (response, int64) {
		t.Helper()
		before := s.deploymentReads.reads.Load()
		history := s.deploymentReads.historyReads.Load()
		got := s.get("/api/v1/apps", withToken(adminToken))
		if got.status != http.StatusOK || s.deploymentReads.historyReads.Load() != history {
			t.Fatalf("GET /api/v1/apps = %d %q, want 200 without reading Deployment history", got.status, got.body)
		}
		return got, s.deploymentReads.reads.Load() - before
	}
	small, smallReads := list()
	var apps []listedApp
	if err := json.Unmarshal([]byte(small.body), &apps); err != nil {
		t.Fatal(err)
	}
	if len(apps) != 1 || apps[0].State != "stopped" || apps[0].LatestDeployment == nil || apps[0].LatestDeployment.ID != "z-newest" {
		t.Fatalf("GET /api/v1/apps = %s, want stopped with newest failed attempt", small.body)
	}
	for i := range 500 {
		// All these attempts tie with the newest attempt's timestamp.
		if err := s.store.SaveDeployment(t.Context(), domain.Deployment{
			ID: fmt.Sprintf("a-%03d", i), AppID: app, CreatedAt: at, Status: domain.DeploymentFailed,
		}); err != nil {
			t.Fatal(err)
		}
	}
	large, largeReads := list()
	if large.body != small.body || largeReads != smallReads {
		t.Errorf("retaining 500 more attempts changed list response or read count (%d → %d): %s", smallReads, largeReads, large.body)
	}
}
