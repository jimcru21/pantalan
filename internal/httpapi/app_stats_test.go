package httpapi_test

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodeinfo"
)

// An App's memory and CPU on its Overview: its live Deployment's
// container's stats.

func TestALiveAppsMemoryAndCPUAreItsLiveContainersStats(t *testing.T) {
	s := newSeam(t)
	node, _, _ := s.readyAppNode("node-b")
	s.onNode(node)
	app := s.createApp("web")
	old := s.deploy(app, "")
	s.runQueued()
	live := s.deploy(app, "")
	s.runQueued()
	idle := s.createApp("idle")
	never := s.createApp("never")
	docker := s.appNodeDocker(node)
	docker.change(func(d *fakeDocker) {
		d.summary.Containers = []nodeinfo.Container{
			{ID: "c-other", State: "running"},
			{ID: "c-old", State: "running", Labels: map[string]string{domain.AppLabel: app, domain.DeploymentLabel: old}},
			{ID: "c-live", State: "running", Labels: map[string]string{domain.AppLabel: app, domain.DeploymentLabel: live}},
		}
		d.stats = map[string]nodeinfo.ContainerStats{
			"c-other": {MemUsed: 1, MemLimit: 2},
			"c-old":   {MemUsed: 3, MemLimit: 4},
			"c-live":  {MemUsed: 100 << 20, MemLimit: 16 << 30, CPUPercent: 12.5, HasCPU: true},
		}
	})

	s.deploy(idle, "")
	before := s.deploymentReads.historyReads.Load()
	for _, status := range []domain.DeploymentStatus{domain.DeploymentQueued, domain.DeploymentFailed} {
		newer := domain.Deployment{
			ID: "newer", AppID: app, Status: status,
			NodeID: domain.FirstNodeID, CreatedAt: s.clock.Now().Add(time.Second),
		}
		if err := s.store.SaveDeployment(t.Context(), newer); err != nil {
			t.Fatal(err)
		}
		got := s.get("/api/v1/apps/"+app+"/stats", withToken(adminToken))
		if got.status != http.StatusOK || field(t, got, "memory_used") != float64(100<<20) ||
			field(t, got, "memory_limit") != float64(16<<30) || field(t, got, "cpu") != 0.125 {
			t.Errorf("GET stats with a newer %s Deployment = %d %q, want 100 MiB of 16 GiB and CPU 0.125 from node-b", status, got.status, got.body)
		}
	}
	for _, id := range []string{never, idle} {
		if got := s.get("/api/v1/apps/"+id+"/stats", withToken(adminToken)); got.status != http.StatusConflict {
			t.Errorf("GET stats of App %s with no live Deployment = %d %q, want 409", id, got.status, got.body)
		}
	}
	if got := s.get("/api/v1/apps/nope/stats", withToken(adminToken)); got.status != http.StatusNotFound {
		t.Errorf("GET stats of no App = %d, want 404", got.status)
	}

	docker.change(func(d *fakeDocker) { d.summary.Containers[2].State = "restarting" })
	if got := s.get("/api/v1/apps/"+app+"/stats", withToken(adminToken)); got.status != http.StatusConflict {
		t.Errorf("GET stats of a live container that isn't running = %d %q, want 409", got.status, got.body)
	}

	docker.change(func(d *fakeDocker) { d.down = errors.New("docker: connection refused") })
	if got := s.get("/api/v1/apps/"+app+"/stats", withToken(adminToken)); got.status != http.StatusServiceUnavailable {
		t.Errorf("GET stats with Docker down = %d, want 503", got.status)
	}
	if s.deploymentReads.historyReads.Load() != before {
		t.Error("GET stats read the App's full Deployment history")
	}
}
