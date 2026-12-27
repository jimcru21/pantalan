package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/service"
)

const imageCleanupPath = "/api/v1/nodes/image-cleanup"

func (s *seam) cleanupState() domain.ImageCleanup {
	s.t.Helper()
	got := s.get(imageCleanupPath, withToken(adminToken))
	if got.status != http.StatusOK {
		s.t.Fatalf("GET cleanup = %d %s", got.status, got.body)
	}
	return decode[domain.ImageCleanup](s.t, got)
}

func (s *seam) setCleanup(enabled bool, credential option) {
	s.t.Helper()
	got := s.do(http.MethodPut, imageCleanupPath, fmt.Sprintf(`{"enabled":%t}`, enabled), credential)
	if got.status != http.StatusOK || decode[domain.ImageCleanup](s.t, got).Enabled != enabled {
		s.t.Fatalf("PUT cleanup %t = %d %s", enabled, got.status, got.body)
	}
}

func (s *seam) legacyImage(node, imageID, source string) (nodeinfo.Image, nodeinfo.Container) {
	s.t.Helper()
	app := s.createPrivateApp("legacy-" + domain.NewID()[:8])
	dep := domain.Deployment{
		ID: domain.NewID(), AppID: app, Ref: "main", BuildType: domain.BuildDockerfile,
		Status: domain.DeploymentSuperseded, NodeID: node, ContainerID: domain.NewID(), CreatedAt: s.clock.Now(),
	}
	dep.Image = "pantalan/" + app + ":" + dep.ID
	var repoDigests []string
	if source != "" {
		dep.Ref, dep.BuildType, dep.Commit, dep.ContainerID = source+":latest", domain.BuildImage, "sha256:"+strings.Repeat("d", 64), ""
		repoDigests = []string{source + "@" + dep.Commit}
	}
	if err := s.store.SaveDeployment(s.t.Context(), dep); err != nil {
		s.t.Fatal(err)
	}
	return nodeinfo.Image{ID: imageID, RepoTags: []string{dep.Image}, RepoDigests: repoDigests}, nodeinfo.Container{ID: dep.ContainerID, ImageID: imageID, State: "exited"}
}

func (s *seam) waitCleanup(node string, at time.Time) domain.ImageCleanupOutcome {
	s.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		got := s.cleanupState().Outcomes[node]
		if got.At.Equal(at) {
			return got
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("outcome on %s at %s = %+v", node, at, got)
		}
	}
}

func (s *seam) cleanupTick(node string) domain.ImageCleanupOutcome {
	s.t.Helper()
	at := s.clock.Now()
	s.dailyTicks <- at
	return s.waitCleanup(node, at)
}

func TestImageCleanupIsOptInAndRetainsVerifiedImagesForSevenDays(t *testing.T) {
	s := newSeam(t)
	node := domain.FirstNodeID
	cred := withToken(adminToken)
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		if got := s.do(method, imageCleanupPath, `{"enabled":true}`); got.status != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s cleanup = %d %s", method, got.status, got.body)
		}
	}
	image, container := s.legacyImage(node, sharedImageID, "")
	s.docker.change(func(d *fakeDocker) {
		d.images = []nodeinfo.Image{image}
		d.summary.Containers = []nodeinfo.Container{container}
	})
	tick(s.dailyTicks)
	if got := s.cleanupState(); got.Enabled || len(got.Outcomes) != 0 {
		t.Fatalf("cleanup ran without opt-in: %+v", got)
	}
	s.setCleanup(true, withSession(s.signedIn()))
	s.cleanupTick(node) // captures the persisted Deployment's exact container ID
	s.docker.change(func(d *fakeDocker) { d.summary.Containers = nil })
	s.clock.advance(time.Second)
	s.cleanupTick(node)
	s.clock.advance(7*24*time.Hour - time.Nanosecond)
	s.restart()
	if !s.cleanupState().Enabled {
		t.Fatal("cleanup setting did not survive restart")
	}
	s.cleanupTick(node)
	if rows := imagesOf(t, s.get(imagesPath(node), cred), "node"); len(rows) != 1 {
		t.Fatalf("image deleted before the seven-day boundary: %+v", rows)
	}
	s.setCleanup(true, cred) // an unchanged request must not reset the clock
	s.clock.advance(time.Nanosecond)
	if got := s.cleanupTick(node); got.Removed != 1 || got.Status != "completed" {
		t.Fatalf("cleanup at the boundary = %+v", got)
	}
	if rows := imagesOf(t, s.get(imagesPath(node), cred), "node"); len(rows) != 0 {
		t.Fatalf("verified unused image survived at the seven-day boundary: %+v", rows)
	}
}

func TestImageCleanupDoesNotTrustTagsAndRestartsRetentionAfterUse(t *testing.T) {
	s := newSeam(t)
	node := domain.FirstNodeID
	cred := withToken(adminToken)
	good, _ := s.legacyImage(node, sharedImageID, "registry.example/fixtures/verified")
	mixed, _ := s.legacyImage(node, "sha256:"+strings.Repeat("b", 64), "registry.example/fixtures/mixed")
	mixed.RepoTags = append(mixed.RepoTags, "keep:manual")
	wrongRepo, _ := s.legacyImage(node, "sha256:"+strings.Repeat("c", 64), "registry.example/fixtures/expected")
	wrongRepo.RepoDigests[0] = strings.Replace(wrongRepo.RepoDigests[0], "expected@", "other@", 1)
	untagged := nodeinfo.Image{ID: "sha256:" + strings.Repeat("e", 64)}
	reassigned, _ := s.legacyImage(node, "sha256:"+strings.Repeat("f", 64), "")
	s.docker.change(func(d *fakeDocker) {
		d.images = []nodeinfo.Image{good, mixed, untagged, wrongRepo, reassigned}
	})
	s.setCleanup(true, cred)
	s.cleanupTick(node)
	s.clock.advance(6 * 24 * time.Hour)
	s.docker.change(func(d *fakeDocker) {
		d.summary.Containers = []nodeinfo.Container{{ID: "some-stopped-container", ImageID: good.ID, State: "exited"}}
	})
	s.cleanupTick(node)
	s.docker.change(func(d *fakeDocker) { d.summary.Containers = nil })
	s.clock.advance(24 * time.Hour)
	if got := s.cleanupTick(node); got.Removed != 0 {
		t.Fatalf("cleanup immediately after reuse = %+v", got)
	}
	s.clock.advance(7 * 24 * time.Hour)
	if got := s.cleanupTick(node); got.Removed != 1 {
		t.Fatalf("cleanup after new grace period = %+v", got)
	}
	rows := imagesOf(t, s.get(imagesPath(node), cred), "node")
	for _, keep := range []nodeinfo.Image{mixed, untagged, wrongRepo, reassigned} {
		if !slices.ContainsFunc(rows, func(row imageRow) bool { return row.ID == keep.ID }) {
			t.Errorf("cleanup removed protected or unverified image %+v", keep)
		}
	}
}

func TestImageCleanupRechecksPolicyProvenanceTagsAndUseOnTheNode(t *testing.T) {
	for _, change := range []string{"policy", "digest", "tags", "container"} {
		t.Run(change, func(t *testing.T) {
			s := newSeam(t)
			cred := withToken(adminToken)
			node, secret := s.addAppNode()
			image, _ := s.legacyImage(node, sharedImageID, "registry.example/fixtures/worker")
			changed := image
			switch change {
			case "digest":
				changed.RepoDigests = nil // same ID and tags cannot stand in for lost evidence
			case "tags":
				changed.RepoTags = append(slices.Clone(image.RepoTags), "keep:manual")
			}
			var reads atomic.Int32
			var armed atomic.Bool
			waiting, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			t.Cleanup(unblock)
			socket := imageEngine(t, []nodeinfo.Image{image}, nil, false, func(w http.ResponseWriter, r *http.Request) bool {
				if !armed.Load() {
					return false
				}
				if r.URL.Path == "/v1.45/images/json" && reads.Add(1) == 2 {
					close(waiting)
					select {
					case <-release:
					case <-r.Context().Done():
						return true
					}
				}
				if reads.Load() >= 2 && r.URL.Path == "/v1.45/images/json" {
					json.NewEncoder(w).Encode([]nodeinfo.Image{changed})
					return true
				}
				if reads.Load() == 2 && change == "container" && r.URL.Path == "/v1.45/containers/json" {
					json.NewEncoder(w).Encode([]nodeinfo.Container{{ID: "new-stopped", ImageID: image.ID, State: "exited"}})
					return true
				}
				return false
			})
			s.connectImageEngine(node, secret, "worker", socket)
			s.setCleanup(true, cred)
			s.cleanupTick(node)
			s.clock.advance(7 * 24 * time.Hour)
			armed.Store(true)
			at := s.clock.Now()
			s.dailyTicks <- at
			select {
			case <-waiting:
			case <-time.After(5 * time.Second):
				t.Fatal("cleanup did not re-inspect the eligible candidate")
			}
			if change == "policy" {
				s.setCleanup(false, cred)
				s.setCleanup(true, cred)
			}
			unblock()
			if got := s.waitCleanup(node, at); got.Status != "skipped" || got.Removed != 0 {
				t.Fatalf("stale authorization after %s changed: %+v", change, got)
			}
			armed.Store(false)
			if rows := imagesOf(t, s.get(imagesPath(node), cred), "worker"); len(rows) != 1 {
				t.Fatalf("image was removed after %s changed: %+v", change, rows)
			}
			if change == "policy" || change == "container" {
				s.clock.advance(time.Second)
				if got := s.cleanupTick(node); got.Removed != 0 {
					t.Fatalf("old unused observation survived %s: %+v", change, got)
				}
				s.clock.advance(7 * 24 * time.Hour)
				if got := s.cleanupTick(node); got.Removed != 1 {
					t.Fatalf("fresh seven-day observation did not allow cleanup after %s: %+v", change, got)
				}
			}
		})
	}
}

func TestImageCleanupIsIndependentAcrossNodesAndOnlyNotifiesReachableFailures(t *testing.T) {
	s := newSeam(t)
	cred := withToken(adminToken)
	first := domain.FirstNodeID
	app, appSecret := s.addAppNode()
	build, buildSecret := s.addBuildNode()
	local, _ := s.legacyImage(first, sharedImageID, "registry.example/fixtures/local")
	remote, _ := s.legacyImage(app, sharedImageID, "registry.example/fixtures/remote")
	s.docker.change(func(d *fakeDocker) { d.images = []nodeinfo.Image{local} })
	appAgent := s.startNodeAgent(appSecret, "worker", withDocker(imageEngine(t, []nodeinfo.Image{remote}, nil, false)))
	s.nodeInList(app, fmt.Sprintf(`{"id":%q,"hostname":"worker"}`, app))
	var fail atomic.Bool
	waiting, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	s.connectImageEngine(build, buildSecret, "builder", imageEngine(t, []nodeinfo.Image{local}, nil, false, func(w http.ResponseWriter, r *http.Request) bool {
		if !fail.Load() || r.URL.Path != "/v1.45/containers/json" {
			return false
		}
		close(waiting)
		<-release
		http.Error(w, `{"message":"containers unavailable"}`, http.StatusInternalServerError)
		return true
	}))
	s.setCleanup(true, cred)
	s.cleanupTick(app)
	initial := s.clock.Now()
	s.waitCleanup(first, initial)
	s.waitCleanup(build, initial)
	s.clock.advance(7 * 24 * time.Hour)
	appAgent.cut()
	s.nodeInList(app, strings.Replace(unreachableNode(app, "worker"), `"role":"build"`, `"role":"app"`, 1))
	tick(s.nodeTicks)
	s.pastReconnectGrace()
	tick(s.nodeTicks)
	fail.Store(true)
	at := s.clock.Now()
	s.dailyTicks <- at
	select {
	case <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("no Build Node inspection")
	}
	if got := s.waitCleanup(first, at); got.Status != "completed" || got.Removed != 1 {
		t.Fatalf("Pantalan's Node did not finish before the Build Node: %+v", got)
	}
	if got := s.waitCleanup(app, at); got.Status != "skipped" || !strings.Contains(got.Reason, "can't be reached") {
		t.Fatalf("disconnected App Node = %+v", got)
	}
	unblock()
	if got := s.waitCleanup(build, at); got.Status != "failed" || !strings.Contains(got.Reason, "containers unavailable") {
		t.Fatalf("reachable Build Node failure = %+v", got)
	}
	fail.Store(false)
	appAgent.reconnect()
	s.nodeInList(app, strings.Replace(readyNode(app, "worker"), `"role":"build"`, `"role":"app"`, 1))
	if rows := imagesOf(t, s.get(imagesPath(app), cred), "worker"); len(rows) != 1 {
		t.Fatalf("cleanup replayed after reconnect: %+v", rows)
	}
	s.clock.advance(24 * time.Hour)
	at = s.clock.Now()
	s.dailyTicks <- at
	if got := s.waitCleanup(app, at); got.Status != "completed" || got.Removed != 1 {
		t.Fatalf("App Node did not recover on the next daily tick: %+v", got)
	}
	if got := s.waitCleanup(build, at); got.Status != "completed" || got.Removed != 0 {
		t.Fatalf("Build Node did not recover or reused another Node's evidence: %+v", got)
	}
	if rows := imagesOf(t, s.get(imagesPath(build), cred), "builder"); len(rows) != 1 {
		t.Fatalf("another Node's verified image licensed Build Node deletion: %+v", rows)
	}
	notices := s.listNotifications()
	var failed, disconnected int
	for _, n := range notices {
		switch {
		case n.Kind == "image_cleanup_failed" && n.Subject.ID == build:
			failed++
		case n.Kind == "node_status_worse" && n.Subject.ID == app:
			disconnected++
		}
	}
	if failed != 1 || disconnected != 1 || len(notices) != 2 {
		t.Fatalf("Notifications = %+v, want one reachable failure and one existing disconnection", notices)
	}
}

func TestImageCleanupRecordsTheImageTheDeploymentActuallyStarted(t *testing.T) {
	s := newSeam(t)
	node := domain.FirstNodeID
	cred := withToken(adminToken)
	app := s.createAppWithHealth("worker", "/ready", 1, 0)
	dep := s.deploy(app, "")
	tag := "pantalan/" + app + ":" + dep
	actual := s.runtime.digestOf(tag)
	impostor := nodeinfo.Image{ID: "sha256:" + strings.Repeat("a", 64), RepoTags: []string{tag}}
	// Reassign the tag once the container has already selected its image.
	s.runtime.afterCreate = func(context.Context) error {
		s.runtime.addImageID(tag, impostor.ID)
		return nil
	}
	s.health.check = func(context.Context, service.HTTPProbe) error { return errors.New("not ready") }
	s.runQueued()
	if got := s.readDeployment(app, dep); got.Status != "failed" || got.ImageID != actual {
		t.Fatalf("Deployment = %+v, want failed startup with the image it actually started", got)
	}
	s.docker.change(func(d *fakeDocker) { d.images = []nodeinfo.Image{{ID: actual}, impostor} })
	s.setCleanup(true, cred)
	s.cleanupTick(node)
	s.clock.advance(7 * 24 * time.Hour)
	s.cleanupTick(node)
	rows := imagesOf(t, s.get(imagesPath(node), cred), "node")
	if len(rows) != 1 || rows[0].ID != impostor.ID {
		t.Fatalf("remaining images = %+v, want only the tag's unverified replacement", rows)
	}
}

func TestImageCleanupRestartsGraceAfterUseBetweenScans(t *testing.T) {
	s := newSeam(t)
	node := domain.FirstNodeID
	cred := withToken(adminToken)
	image, _ := s.legacyImage(node, sharedImageID, "registry.example/fixtures/reused")
	s.docker.change(func(d *fakeDocker) { d.images = []nodeinfo.Image{image} })
	s.setCleanup(true, cred)
	s.cleanupTick(node)

	s.clock.advance(6 * 24 * time.Hour)
	app := s.createAppWithHealth("worker", "/ready", 1, 0)
	dep := s.deploy(app, "")
	s.runtime.beforeStart = func(context.Context) error {
		s.runtime.addImageID("pantalan/"+app+":"+dep, image.ID)
		return nil
	}
	s.health.check = func(context.Context, service.HTTPProbe) error { return errors.New("not ready") }
	s.runQueued()
	if got := s.readDeployment(app, dep); got.Status != "failed" || got.ImageID != image.ID {
		t.Fatalf("Deployment = %+v, want it to have used the image and failed readiness", got)
	}

	s.clock.advance(24 * time.Hour)
	if got := s.cleanupTick(node); got.Removed != 0 || got.Status != domain.ImageCleanupCompleted {
		t.Fatalf("use between scans did not reset the grace period: %+v", got)
	}
	s.clock.advance(7 * 24 * time.Hour)
	if got := s.cleanupTick(node); got.Removed != 1 {
		t.Fatalf("image not removed after seven new days of observed disuse: %+v", got)
	}
}

func TestImageCleanupContinuesPastDockerConflict(t *testing.T) {
	s := newSeam(t)
	node, secret := s.addAppNode()
	first, _ := s.legacyImage(node, "sha256:"+strings.Repeat("a", 64), "registry.example/fixtures/first")
	second, _ := s.legacyImage(node, "sha256:"+strings.Repeat("b", 64), "registry.example/fixtures/second")
	s.connectImageEngine(node, secret, "worker", imageEngine(t, []nodeinfo.Image{first, second}, nil, false, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodDelete || !strings.HasSuffix(r.URL.Path, first.ID) {
			return false
		}
		http.Error(w, `{"message":"image is referenced in multiple repositories"}`, http.StatusConflict)
		return true
	}))
	cred := withToken(adminToken)
	s.setCleanup(true, cred)
	s.cleanupTick(node)
	s.clock.advance(7 * 24 * time.Hour)
	got := s.cleanupTick(node)
	if got.Status != domain.ImageCleanupFailed || got.Removed != 1 || !strings.Contains(got.Reason, "multiple repositories") {
		t.Fatalf("expected a failure with one independent removal, got %+v", got)
	}
	if rows := imagesOf(t, s.get(imagesPath(node), cred), "worker"); len(rows) != 1 || rows[0].ID != first.ID {
		t.Fatalf("expected only the conflicted image to remain, got %+v", rows)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if slices.ContainsFunc(s.listNotifications(), func(n notification) bool {
			return n.Kind == string(domain.NotificationImageCleanupFailed) && n.Subject.ID == node && strings.Contains(n.Message, "multiple repositories")
		}) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("expected a cleanup failure Notification about the conflict")
		}
	}
}

func TestImageCleanupDoesNotAgeFailedOrBusyInspections(t *testing.T) {
	s := newSeam(t)
	node := domain.FirstNodeID
	cred := withToken(adminToken)
	image, _ := s.legacyImage(node, sharedImageID, "registry.example/fixtures/local")
	s.docker.change(func(d *fakeDocker) {
		d.images = []nodeinfo.Image{image}
		d.listErr = errors.New("container list failed")
	})
	s.setCleanup(true, cred)
	if got := s.cleanupTick(node); got.Status != "failed" {
		t.Fatalf("failed inspection = %+v", got)
	}
	s.docker.change(func(d *fakeDocker) { d.listErr = nil })
	app := s.createPrivateApp("building")
	held := s.builder.hold()
	t.Cleanup(held.finish)
	s.deploy(app, "")
	done := s.runQueuedInBackground()
	held.started(t)
	s.clock.advance(7 * 24 * time.Hour)
	if got := s.cleanupTick(node); got.Status != "skipped" || !strings.Contains(got.Reason, "busy") {
		t.Fatalf("busy cleanup = %+v", got)
	}
	held.finish()
	<-done
	s.clock.advance(7 * 24 * time.Hour)
	if got := s.cleanupTick(node); got.Removed != 0 || got.Status != "completed" {
		t.Fatalf("first successful observation = %+v", got)
	}
	s.clock.advance(7 * 24 * time.Hour)
	if got := s.cleanupTick(node); got.Removed != 1 {
		t.Fatalf("after a full grace period = %+v", got)
	}
}
