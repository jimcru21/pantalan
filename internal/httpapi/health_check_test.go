package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/health"
)

// A Deployment of an App with a serving Domain goes live once its
// container answers HTTP. An App with none, such as a worker, may never
// answer HTTP, so its Deployment skips the health check: it goes live once
// its container has stayed running through a short settle period.

// settle is longer than the settle period, which is a few seconds.
const settle = 10 * time.Second

// deploymentStatus is the status of the App's Deployment, as the API says.
func (s *seam) deploymentStatus(appID, depID string) string {
	s.t.Helper()
	return field(s.t, s.get("/api/v1/apps/"+appID+"/deployments/"+depID, withToken(adminToken)), "status").(string)
}

// settleAfter times the settle period: on the clock while timedSettle,
// else at once.
func (s *seam) settleAfter(d time.Duration) <-chan time.Time {
	if s.timedSettle {
		return s.clock.After(d)
	}
	return s.clock.After(0)
}

// runQueuedThroughSettle runs every queued Deployment of an App with no
// serving Domain to its end, letting the settle period pass.
func (s *seam) runQueuedThroughSettle() {
	s.t.Helper()
	done := s.runQueuedInBackground()
	s.clock.waitForTimer(s.t)
	s.clock.advance(settle)
	<-done
}

func TestADeploymentOfAnAppWithNoDomainGoesLiveWithoutTheHealthCheckOnceItsContainerKeepsRunning(t *testing.T) {
	s := newSeam(t)
	s.timedSettle = true
	app := s.createAppWithHealth("worker", "", 25, 30)
	dep := s.deploy(app, "")

	done := s.runQueuedInBackground()
	s.clock.waitForTimer(t)
	if got := s.deploymentStatus(app, dep); got != "starting" {
		t.Errorf("status during the settle period = %q, want starting", got)
	}
	assertPhaseTimings(t, s.plainLog(app, dep), "fetch", "build")
	s.clock.advance(settle)
	<-done

	if got := s.deploymentStatus(app, dep); got != "live" {
		t.Errorf("status after the settle period = %q, want live", got)
	}
	if got := s.health.calls(); len(got) != 0 {
		t.Errorf("health checks = %v, want none", got)
	}
	log := s.plainLog(app, dep)
	assertPhaseTimings(t, log, "fetch", "build", "start")
	inOrder(t, log, "skipping the HTTP health check: the App has no serving Domain",
		"==> the start took", "==> live, private")
}

func TestADeploymentWhoseContainerExitsDuringTheSettlePeriodFailsAndThePreviousStaysLive(t *testing.T) {
	s := newSeam(t)
	s.timedSettle = true
	app := s.createPrivateApp("worker")
	live := s.deploy(app, "")
	s.runQueuedThroughSettle()

	s.runtime.crash()
	next := s.deploy(app, "")
	s.runQueuedThroughSettle()

	if got := s.deploymentStatus(app, next); got != "failed" {
		t.Errorf("status of the Deployment whose container exited = %q, want failed", got)
	}
	log := s.plainLog(app, next)
	assertPhaseTimings(t, log, "fetch", "build", "start")
	inOrder(t, log, "for the container to keep running", "==> the start took",
		"==> deployment failed: the container stopped")
	if got := s.deploymentStatus(app, live); got != "live" {
		t.Errorf("status of the previous Deployment = %q, want live", got)
	}
	if got := s.runtime.containersOf(app); len(got) != 1 {
		t.Errorf("containers of the App = %v, want only the previous one", got)
	}
}

func (s *seam) createAppWithHealth(name, path string, timeout, grace int) string {
	s.t.Helper()
	body := fmt.Sprintf(`{"project_id":%q,"node_id":%q,"name":%q,"repo_url":"https://example.test/acme/%s.git","port":8080,"http_health_path":%q,"http_health_timeout_seconds":%d,"http_health_grace_seconds":%d}`,
		s.project(), s.assignedAppNode(), name, name, path, timeout, grace)
	got := s.do(http.MethodPost, "/api/v1/apps", body, withToken(adminToken))
	if got.status != http.StatusCreated {
		s.t.Fatalf("create App = %d %q, want 201", got.status, got.body)
	}
	return field(s.t, got, "id").(string)
}

func TestDeploymentReadinessKeepsPreviousTrafficOnLocalAndAddedAppNodes(t *testing.T) {
	for _, name := range []string{"local", "remote"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSeam(t)
			var agent *fakeNodeAgent
			node := domain.FirstNodeID
			checker, runtime := s.health, s.runtime
			if name == "remote" {
				node, _, agent = s.readyAppNode("node-b")
				s.onNode(node)
				checker, runtime = agent.health, s.appNode(node)
			}
			var replacing atomic.Bool
			checker.mu.Lock()
			checker.check = health.NewHTTP(func(ctx context.Context, id string) error {
				if _, alias := runtime.networkOf(id); replacing.Load() && alias == "web" {
					t.Error("unready replacement has the live App's Internal name")
				}
				running, err := runtime.Running(ctx, id)
				if err == nil && !running {
					return fmt.Errorf("container %s is not running on %s", id, node)
				}
				return err
			}).Wait
			checker.mu.Unlock()

			var replacementProbes atomic.Int32
			var ready atomic.Bool
			liveBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/ready" {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				fmt.Fprint(w, "previous Deployment")
			}))
			defer liveBackend.Close()
			replacementBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/ready" {
					replacementProbes.Add(1)
					if ready.Load() {
						w.WriteHeader(http.StatusNoContent)
					} else {
						http.Error(w, "private response body", http.StatusServiceUnavailable)
					}
				} else {
					fmt.Fprint(w, "replacement Deployment")
				}
			}))
			defer replacementBackend.Close()

			runtime.listenAt(liveBackend.Listener.Addr().String())
			app := s.createAppWithHealth("web", "/ready", 1, 0)
			live := s.deploy(app, "")
			s.runQueued() // /ready opts in while there is no serving Domain
			if got := s.deploymentStatus(app, live); got != "live" {
				t.Fatalf("private App: status = %s; log %s", got, s.plainLog(app, live))
			}

			const host = "web.example.test"
			s.mustAddDomain(app, host)
			if agent != nil {
				agent.waitServes(host, http.StatusOK)
			}
			runtime.listenAt(replacementBackend.Listener.Addr().String())
			replacing.Store(true)
			replacement := s.deploy(app, "")
			s.runQueued()
			if got := s.deploymentStatus(app, replacement); got != "failed" {
				t.Errorf("replacement status = %s, want failed", got)
			}
			if got := s.deploymentStatus(app, live); got != "live" {
				t.Errorf("previous status = %s, want live", got)
			}
			if replacementProbes.Load() == 0 {
				t.Error("the replacement's readiness endpoint was never probed")
			}
			if agent != nil {
				if got := agent.request(host); got.status != http.StatusOK || got.body != "previous Deployment" {
					t.Errorf("added App Node routed %d %q, not the previous Deployment", got.status, got.body)
				}
				if got := s.health.calls(); len(got) != 0 {
					t.Errorf("first Node also probed the remote App: %v", got)
				}
			} else if target := s.router.table()[host]; target != liveBackend.Listener.Addr().String() {
				t.Errorf("local route = %s, not the previous Deployment", target)
			}

			log := s.plainLog(app, replacement)
			inOrder(t, log, "path /ready, timeout 1s, startup grace period 0s", "the HTTP health check took", "the previous Deployment remains live", "status 503")
			if strings.Contains(log, "private response body") || strings.Count(log, "status 503") != 1 {
				t.Errorf("Deployment Log leaked the response body or repeated the error: %s", log)
			}

			ready.Store(true)
			next := s.deploy(app, "")
			s.runQueued()
			if got := s.deploymentStatus(app, next); got != "live" {
				t.Fatalf("healthy replacement status = %s; log %s", got, s.plainLog(app, next))
			}
			containers := runtime.containersOf(app)
			if len(containers) != 1 {
				t.Fatalf("containers after cutover = %v, want only the healthy replacement", containers)
			}
			if _, alias := runtime.networkOf(containers[0]); alias != "web" {
				t.Errorf("healthy replacement's alias = %q, want web", alias)
			}
		})
	}
}

// A Domain that's off still serves the App once turned on, so the App
// must answer HTTP.
func TestADeploymentOfAnAppWhoseServingDomainsAreAllOffRunsTheHealthCheck(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	if got := s.setEnabled(app, "web.example.test", false); got.status != 200 {
		t.Fatalf("turn the Domain off = %d %q, want 200", got.status, got.body)
	}
	dep := s.deploy(app, "")
	s.runQueued()

	up := s.upstreamOf(app, dep)
	if got := s.health.calls(); !slices.Equal(got, []string{up}) {
		t.Errorf("health checks = %v, want one on %s", got, up)
	}
	if got := s.deploymentStatus(app, dep); got != "live" {
		t.Errorf("status = %q, want live", got)
	}
}

// The App's Domains are read when its container has started, not when
// its Deployment began, so a serving Domain added mid-build counts.
func TestADeploymentOfAnAppGivenAServingDomainWhileItBuildsRunsTheHealthCheck(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("web")
	builds := s.builder.hold()
	dep := s.deploy(app, "")
	ran := s.runQueuedInBackground()
	builds.started(t)

	s.mustAddDomain(app, "web.example.test")
	builds.finish()
	<-ran

	up := s.upstreamOf(app, dep)
	if got := s.health.calls(); !slices.Equal(got, []string{up}) {
		t.Errorf("health checks = %v, want one on %s", got, up)
	}
	if got := s.deploymentStatus(app, dep); got != "live" {
		t.Errorf("status = %q, want live", got)
	}
}

func TestADeploymentOfAnAppWithADomainRunsTheHealthCheck(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	dep := s.deploy(app, "")
	s.runQueued()

	up := s.upstreamOf(app, dep)
	if got := s.health.calls(); !slices.Equal(got, []string{up}) {
		t.Errorf("health checks = %v, want one on %s", got, up)
	}
	if log := s.plainLog(app, dep); !strings.Contains(log, "HTTP health check: path /, timeout 1m0s, startup grace period 0s") {
		t.Errorf("Deployment Log %q does not name the health check", log)
	}
	if got := s.deploymentStatus(app, dep); got != "live" {
		t.Errorf("status = %q, want live", got)
	}
}
