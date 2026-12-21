package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodeinfo"
)

func (c *countedDeployments) CurrentDeployments(ctx context.Context, appID string) (domain.AppDeployments, error) {
	c.reads.Add(1)
	if c.failPolling.Load() {
		return domain.AppDeployments{}, errors.New("deployment storage unavailable")
	}
	return c.Store.CurrentDeployments(ctx, appID)
}

func TestCurrentAppStaysWithTheLiveAppNodeAfterAFailedMove(t *testing.T) {
	s := newSeam(t)
	s.publicIP.set("198.51.100.7")
	app, node, agent := s.midMove()
	agent.publicIP.set("203.0.113.20")
	path := "/api/v1/apps/" + app
	read := func() (string, domain.Deployment, *domain.AppDeployments) {
		t.Helper()
		got := s.get(path, withToken(adminToken))
		var current struct {
			State     string                 `json:"state"`
			NodeID    string                 `json:"node_id"`
			ProjectIP string                 `json:"public_ip"`
			ServingIP string                 `json:"serving_public_ip"`
			Summary   *domain.AppDeployments `json:"deployment_summary"`
		}
		if err := json.Unmarshal([]byte(got.body), &current); got.status != http.StatusOK || err != nil ||
			current.State != "running" || current.NodeID != node || current.ProjectIP != "203.0.113.20" || current.Summary == nil || current.Summary.Live == nil {
			t.Fatalf("GET during the move = %d %q (%v), want a running App in the new Project with a live Deployment", got.status, got.body, err)
		}
		return current.ServingIP, *current.Summary.Live, current.Summary
	}
	checkNode := func(d domain.Deployment, ip, wantIP string, docker *fakeDocker, rt *fakeRuntime, memory int, line string) {
		t.Helper()
		if ip != wantIP {
			t.Errorf("Serving Public IP = %q, want %q", ip, wantIP)
		}
		docker.change(func(f *fakeDocker) {
			f.summary.Containers = []nodeinfo.Container{appContainer(d.ContainerID, app, d.ID)}
			f.stats = map[string]nodeinfo.ContainerStats{d.ContainerID: {MemUsed: uint64(memory), MemLimit: 1024}}
		})
		stats := s.get(path+"/stats", withToken(adminToken))
		if stats.status != http.StatusOK || field(t, stats, "memory_used") != float64(memory) {
			t.Errorf("live Usage = %d %q, want %d from the App Node %q", stats.status, stats.body, memory, d.NodeID)
		}
		rt.print(d.ContainerID, line)
		es := s.stream(appLogPath(app), withToken(adminToken))
		if got, _ := textUntil(t, es, line); got != line {
			t.Errorf("App Log = %q, want %q from the App Node %q", got, line, d.NodeID)
		}
	}
	_, original, _ := read()
	s.builder.fail("cannot build on the new App Node")
	for i := range 3 {
		if i > 0 {
			s.clock.advance(time.Second)
			s.deploy(app, "")
		}
		s.runQueued()
	}
	s.restart()
	s.reconnected(node, agent)
	s.wantServedOnFirstNode("web.example.test", "letsencrypt")
	ip, old, current := read()
	if original.ID != old.ID || len(current.Recent) != 3 || current.Recent[0].Status != domain.DeploymentFailed ||
		slices.ContainsFunc(current.Recent, func(d domain.Deployment) bool { return d.ID == old.ID }) {
		t.Fatalf("after the failed move: live = %s, recent = %+v, want the original live outside recent", old.ID, current.Recent)
	}
	checkNode(old, ip, "198.51.100.7", s.docker, s.runtime, 128, "original Node\n")

	s.builder.fail("")
	s.clock.advance(time.Second)
	s.deploy(app, "")
	s.liveOnNodeB(app, agent)
	ip, replacement, _ := read()
	if replacement.ID == old.ID || replacement.NodeID != node {
		t.Fatalf("replacement = %+v, want a new live Deployment on %s", replacement, node)
	}
	checkNode(replacement, ip, "203.0.113.20", s.appNodeDocker(node), s.appNode(node), 256, "replacement Node\n")
}

func (c *countedDeployments) CommitAppMove(ctx context.Context, dep domain.Deployment, previousID string, hosts []string) error {
	if f := c.refuseMoveCommit.Swap(nil); f != nil {
		return (*f)()
	}
	return c.Store.CommitAppMove(ctx, dep, previousID, hosts)
}

func (c *countedDeployments) SaveDeployment(ctx context.Context, d domain.Deployment) error {
	if d.Status == domain.DeploymentSuperseded {
		if f := c.beforeRetireSave.Swap(nil); f != nil {
			(*f)()
		}
	}
	return c.Store.SaveDeployment(ctx, d)
}

func TestCurrentAppShowsTheServingNodeBeforeTheReplacementIsRecordedLive(t *testing.T) {
	s := newSeam(t)
	s.publicIP.set("198.51.100.7")
	app, _, agent := s.midMove()
	agent.publicIP.set("203.0.113.20")
	check := func() {
		got := s.get("/api/v1/apps/"+app, withToken(adminToken))
		if got.status != http.StatusOK || field(t, got, "serving_public_ip") != "203.0.113.20" {
			t.Errorf("GET after Serving switched but before the replacement was recorded live = %d %q", got.status, got.body)
		}
	}
	s.deploymentReads.beforeRetireSave.Store(&check)
	s.runQueued()
	if s.deploymentReads.beforeRetireSave.Load() != nil {
		t.Fatal("the previous Deployment was never retired")
	}
}

func TestCurrentAppKeepsRecentLiveAndActiveFactsWithoutReadingHistory(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("shop")
	path := "/api/v1/apps/" + app
	type appResponse struct {
		State   domain.AppState `json:"state"`
		Summary *struct {
			Recent []domain.Deployment `json:"recent"`
			Live   *domain.Deployment  `json:"live"`
			Active []domain.Deployment `json:"active"`
			Total  int                 `json:"total"`
		} `json:"deployment_summary"`
	}
	read := func() (appResponse, int, int64) {
		t.Helper()
		reads, history := s.deploymentReads.reads.Load(), s.deploymentReads.historyReads.Load()
		got := s.get(path, withToken(adminToken))
		var state appResponse
		if err := json.Unmarshal([]byte(got.body), &state); got.status != http.StatusOK || err != nil || state.Summary == nil {
			t.Fatalf("GET the App = %d %q, want current Deployment facts (%v)", got.status, got.body, err)
		}
		if s.deploymentReads.historyReads.Load() != history {
			t.Fatal("GET the App materialized full Deployment history")
		}
		return state, len(got.body), s.deploymentReads.reads.Load() - reads
	}
	idle, _, _ := read()
	if idle.State != domain.AppStateNotDeployed || idle.Summary.Total != 0 || idle.Summary.Live != nil || idle.Summary.Recent == nil || idle.Summary.Active == nil {
		t.Fatalf("empty App = %+v, %+v", idle, idle.Summary)
	}

	at := s.clock.Now()
	save := func(id string, status domain.DeploymentStatus, build domain.BuildType, offset time.Duration) {
		t.Helper()
		revision := id + "-revision"
		if build == domain.BuildImage {
			revision = "sha256:image-revision"
		}
		if err := s.store.SaveDeployment(t.Context(), domain.Deployment{
			ID: id, AppID: app, CreatedAt: at.Add(offset), Status: status, BuildType: build, Commit: revision,
		}); err != nil {
			t.Fatal(err)
		}
	}
	save("live", domain.DeploymentLive, domain.BuildDockerfile, -time.Hour)
	save("older-active", domain.DeploymentStarting, domain.BuildDockerfile, -time.Minute)
	save("a", domain.DeploymentFailed, domain.BuildDockerfile, 0)
	save("b", domain.DeploymentCancelled, domain.BuildDockerfile, 0)
	save("z", domain.DeploymentFailed, domain.BuildImage, 0)
	small, smallBytes, smallReads := read()
	assert := func(got appResponse, total int) {
		t.Helper()
		if got.State != domain.AppStateRunning || got.Summary.Total != total || got.Summary.Live == nil || got.Summary.Live.ID != "live" {
			t.Fatalf("App with %d attempts = %+v, %+v", total, got, got.Summary)
		}
		var ids []string
		for _, dep := range got.Summary.Recent {
			ids = append(ids, dep.ID)
		}
		if !slices.Equal(ids, []string{"z", "b", "a"}) || got.Summary.Recent[0].Commit != "sha256:image-revision" || got.Summary.Recent[2].Commit != "a-revision" {
			t.Errorf("recent Deployments = %+v", got.Summary.Recent)
		}
		if len(got.Summary.Active) != 1 || got.Summary.Active[0].ID != "older-active" {
			t.Errorf("active Deployments = %+v, want the attempt outside recent rows", got.Summary.Active)
		}
	}
	assert(small, 5)
	for i := range 512 {
		save(fmt.Sprintf("older-%03d", i), domain.DeploymentSuperseded, domain.BuildDockerfile, -2*time.Hour)
	}
	// Updating a Deployment does not create another history row.
	save("z", domain.DeploymentFailed, domain.BuildImage, 0)
	large, largeBytes, largeReads := read()
	assert(large, 517)
	if largeBytes > smallBytes+8 || largeReads != smallReads || smallReads == 0 {
		t.Errorf("GET App grew from %d bytes/%d reads to %d bytes/%d reads", smallBytes, smallReads, largeBytes, largeReads)
	}
	got := s.get(path+"/deployments", withToken(adminToken))
	var history []domain.Deployment
	if err := json.Unmarshal([]byte(got.body), &history); got.status != http.StatusOK || err != nil || len(history) != 517 {
		t.Fatalf("GET full history = %d, %d rows (%v), want all 517 Deployments", got.status, len(history), err)
	}
	if history[0].ID != "z" || history[len(history)-1].ID != "older-000" {
		t.Errorf("full history order = %q…%q, want newest first with ID tie-break", history[0].ID, history[len(history)-1].ID)
	}
}
