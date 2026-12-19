package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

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
	reads        atomic.Int64
	historyReads atomic.Int64
	failPolling  atomic.Bool
	// afterProjectRead, when set, runs once, just after the next Project
	// read: a test's way in to a request under way.
	afterProjectRead atomic.Pointer[func()]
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

func (c *countedDeployments) LatestDeployments(ctx context.Context) ([]domain.Deployment, error) {
	c.reads.Add(1)
	return c.Store.LatestDeployments(ctx)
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
