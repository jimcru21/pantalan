package httpapi_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/service"
)

func (s *seam) rollback(appID, deploymentID string, opts ...option) response {
	s.t.Helper()
	return s.do(http.MethodPost, "/api/v1/apps/"+appID+"/deployments/"+deploymentID+"/rollback", "", opts...)
}

func (s *seam) readDeployment(appID, id string) deployment {
	s.t.Helper()
	return decodeDeployment(s.t, id, s.get("/api/v1/apps/"+appID+"/deployments/"+id, withToken(adminToken)), http.StatusOK)
}

func TestGitRollbackUsesOriginalImageWithUnavailableSource(t *testing.T) {
	for _, tc := range []struct {
		name         string
		added, build bool
		recoverImage bool
	}{
		{name: "first node"},
		{name: "added node", added: true},
		{name: "first node prefers Local image with Build Node", build: true},
		{name: "added node prefers Local image with Build Node", added: true, build: true},
		{name: "first node with registry recovery", build: true, recoverImage: true},
		{name: "added node with registry recovery", added: true, build: true, recoverImage: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newSeam(t)
			if tc.build {
				s.readyBuildNode("builder")
			}
			runtime, health := s.runtime, s.health
			if tc.added {
				node, _, agent := s.readyAppNode("workloads")
				s.onNode(node)
				runtime, health = s.appNode(node), agent.health
			}
			app := s.createPrivateApp("web")
			originalID := s.deploy(app, "v1")
			currentID := s.deploy(app, "v2")
			s.runQueued()
			original := s.readDeployment(app, originalID)
			if original.Status != "superseded" || original.ImageID == "" {
				t.Fatalf("original Deployment has no recorded immutable image: %+v", original)
			}
			if tc.recoverImage {
				if err := runtime.RemoveImage(t.Context(), original.Image); err != nil {
					t.Fatal(err)
				}
			}
			beforePulls := len(runtime.pulls())
			s.source.private("https://example.test/acme/web")
			s.source.private("https://example.test/acme/current")
			path := "/api/v1/apps/" + app
			const repo = "https://example.test/acme/current.git"
			settings := fmt.Sprintf(`{"project_id":%q,"name":"web","repo_url":%q,"branch":"main","port":9090,"http_health_path":"/ready"}`, s.project(), repo)
			if got := s.do(http.MethodPut, path, settings, withToken(adminToken)); got.status != http.StatusOK {
				t.Fatalf("change Source and runtime settings: %d %s", got.status, got.body)
			}
			if got := s.do(http.MethodPut, path+"/env", envBody(t, "MESSAGE=current\n"), withToken(adminToken)); got.status != http.StatusOK {
				t.Fatalf("change Env Vars: %d %s", got.status, got.body)
			}

			queued := decodeDeployment(t, "rollback", s.rollback(app, originalID, withSession(s.signedIn())), http.StatusAccepted)
			if queued.Status != "queued" || queued.RollbackOf != originalID || queued.ID == originalID {
				t.Fatalf("rollback did not link a new Deployment: %+v", queued)
			}
			s.runQueued()
			live := s.readDeployment(app, queued.ID)
			if live.Status != "live" || live.Commit != original.Commit || live.ImageID != original.ImageID {
				t.Fatalf("rollback did not run the original image: %+v\n%s", live, s.plainLog(app, live.ID))
			}
			if got := s.deploymentStatus(app, currentID); got != "superseded" {
				t.Errorf("previous Deployment = %s, want superseded", got)
			}
			if got := field(t, s.get(path, withToken(adminToken)), "repo_url"); got != repo {
				t.Errorf("configured Source = %q, want %q", got, repo)
			}
			if got := len(s.builder.requests()) + len(s.nodeBuilder.requests()); got != 2 {
				t.Errorf("builds = %d, want only the two original builds", got)
			}
			if !tc.recoverImage && live.Image != original.ImageID {
				t.Errorf("Local rollback created an unnecessary image tag: %q", live.Image)
			}
			if got := len(runtime.pulls()) - beforePulls; tc.recoverImage && got != 1 || !tc.recoverImage && got != 0 {
				t.Errorf("rollback registry pulls = %d, recovery needed = %v", got, tc.recoverImage)
			}
			if checks := health.calls(); len(checks) != 1 || !strings.HasSuffix(checks[0], "/ready") {
				t.Errorf("rollback health probes = %v, want the current readiness path", checks)
			}
			if ids := runtime.containersOf(app); len(ids) != 1 || runtime.envOf(ids[0])["MESSAGE"] != "current" || runtime.envOf(ids[0])["PORT"] != "9090" {
				t.Errorf("rollback did not start one container with current Env Vars and port: %v", ids)
			}
		})
	}
}

func TestGitRollbackFailuresLeaveLiveDeploymentServing(t *testing.T) {
	for _, failure := range []string{"missing artifact", "health check"} {
		t.Run(failure, func(t *testing.T) {
			t.Parallel()
			s := newSeam(t)
			app := s.createPrivateApp("web")
			const host = "web.example.test"
			s.mustAddDomain(app, host)
			earlierID := s.deploy(app, "v1")
			liveID := s.deploy(app, "v2")
			s.runQueued()
			upstream := s.router.table()[host]
			if upstream == "" {
				t.Fatal("original route was never established")
			}
			wantLog := "the rollback image is unavailable"
			if failure == "missing artifact" {
				if err := s.runtime.RemoveImage(t.Context(), s.readDeployment(app, earlierID).Image); err != nil {
					t.Fatal(err)
				}
			} else {
				wantLog = "replacement did not answer"
				s.health.mu.Lock()
				s.health.check = func(context.Context, service.HTTPProbe) error { return errors.New(wantLog) }
				s.health.mu.Unlock()
			}
			rollback := decodeDeployment(t, "rollback", s.rollback(app, earlierID, withToken(adminToken)), http.StatusAccepted)
			s.runQueued()
			if got := s.readDeployment(app, rollback.ID); got.Status != "failed" || !strings.Contains(s.plainLog(app, got.ID), wantLog) {
				t.Errorf("failed rollback = %+v, want a failure logged as %q: %s", got, wantLog, s.plainLog(app, got.ID))
			}
			if got := s.deploymentStatus(app, liveID); got != "live" {
				t.Errorf("original live Deployment = %s", got)
			}
			if got := s.router.table()[host]; got != upstream {
				t.Errorf("proxy upstream = %q, want unchanged %q", got, upstream)
			}
			if got := s.runtime.containersOf(app); len(got) != 1 {
				t.Errorf("containers = %v, want only the live Deployment", got)
			}
		})
	}
}

func TestGitRollbackRetentionAllowsOnlyConfirmedUnusedImageDeletion(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("web")
	first := s.deploy(app, "v1")
	second := s.deploy(app, "v2")
	s.runQueued()
	old, live := s.readDeployment(app, first), s.readDeployment(app, second)
	if old.ImageID == "" || live.ImageID == "" || old.ImageID == live.ImageID {
		t.Fatalf("want two distinct persisted images, got %q and %q", old.ImageID, live.ImageID)
	}
	s.docker.change(func(d *fakeDocker) {
		d.images = []nodeinfo.Image{
			{ID: old.ImageID, RepoTags: []string{old.Image}},
			{ID: live.ImageID, RepoTags: []string{live.Image}},
		}
		d.summary.Containers = []nodeinfo.Container{
			{ID: "live-container", ImageID: live.ImageID, State: "running"},
		}
	})
	const node = domain.FirstNodeID
	auth := withToken(adminToken)
	var inventory domain.LocalImageInventory
	if got := s.get(imagesPath(node), auth); got.status == http.StatusOK {
		inventory = decode[domain.LocalImageInventory](t, got)
	}
	if len(inventory.Images) != 2 || !inventory.Images[0].ImageRetained || !inventory.Images[1].ImageRetained {
		t.Fatalf("inventory did not label both retained images: %+v", inventory)
	}
	if got := deleteImage(t, s, node, old.ImageID, []string{old.Image}, auth); got.status != http.StatusConflict || !strings.Contains(got.body, "confirm the loss of rollback") {
		t.Errorf("deleting without explicit confirmation = %d %s", got.status, got.body)
	}
	remove := func(d deployment) response {
		return s.do(http.MethodDelete, imagesPath(node)+"/"+d.ImageID,
			fmt.Sprintf(`{"tags":[%q],"allow_rollback_loss":true}`, d.Image), auth)
	}
	if got := remove(live); got.status != http.StatusConflict || !strings.Contains(got.body, "referenced by a container") {
		t.Errorf("confirming deletion of an in-use image = %d %s", got.status, got.body)
	}
	if got := remove(old); got.status != http.StatusNoContent {
		t.Fatalf("confirmed deletion = %d %s, want 204", got.status, got.body)
	}
	if got := imagesOf(t, s.get(imagesPath(node), auth), "node"); len(got) != 1 || got[0].ID != live.ImageID {
		t.Errorf("after deletion = %+v, want only the live image", got)
	}
	if got := s.readDeployment(app, first); got.ImageRetained {
		t.Errorf("deleted Local image still listed as retained: %+v", got)
	}
}

func TestGitRollbackRejectsIneligibleTargetsWithoutQueueing(t *testing.T) {
	s := newSeam(t)
	app := s.createPrivateApp("web")
	image := s.imageApp("image", "ghcr.io/acme/app:latest")
	imageDeployment := s.deploy(image, "")
	failed := s.deploy(app, unfetchableRef)
	s.runQueued()
	cancelled := s.deploy(app, "")
	if got := s.do(http.MethodPost, "/api/v1/apps/"+app+"/deployments/"+cancelled+"/cancel", "", withToken(adminToken)); got.status != http.StatusOK {
		t.Fatalf("cancel: %d %s", got.status, got.body)
	}
	queued := s.deploy(app, "")
	for _, tc := range []struct {
		app, id string
		want    int
	}{
		{app, queued, http.StatusConflict},
		{app, failed, http.StatusConflict},
		{app, cancelled, http.StatusConflict},
		{image, imageDeployment, http.StatusConflict},
		{app, imageDeployment, http.StatusNotFound},
		{app, "missing", http.StatusNotFound},
	} {
		history := "/api/v1/apps/" + tc.app + "/deployments"
		before := s.get(history, withToken(adminToken))
		if got := s.rollback(tc.app, tc.id, withToken(adminToken)); got.status != tc.want {
			t.Errorf("rollback of %s: %d %s, want %d", tc.id, got.status, got.body, tc.want)
		}
		if after := s.get(history, withToken(adminToken)); after.body != before.body {
			t.Errorf("refused rollback of %s changed history", tc.id)
		}
	}
}
