package httpapi_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// An App's Volumes are paths in its container whose files Pantalan keeps
// across Deployments, restarts and rollbacks (see GLOSSARY.md). Each
// Deployment mounts the App's Volumes; a change takes effect on the next.

func (s *seam) addVolume(appID, path string) response {
	s.t.Helper()
	return s.do(http.MethodPost, "/api/v1/apps/"+appID+"/volumes", fmt.Sprintf(`{"path":%q}`, path), withToken(adminToken))
}

// mustAddVolume adds a Volume at path to the App, failing unless it's a
// 201, and returns the Volume's ID.
func (s *seam) mustAddVolume(appID, path string) string {
	s.t.Helper()
	got := s.addVolume(appID, path)
	if got.status != http.StatusCreated {
		s.t.Fatalf("add Volume %s = %d %q, want 201", path, got.status, got.body)
	}
	for _, v := range field(s.t, got, "volumes").([]any) {
		if v := v.(map[string]any); v["path"] == path {
			return v["id"].(string)
		}
	}
	s.t.Fatalf("the App after adding Volume %s has no Volume there: %s", path, got.body)
	return ""
}

// deployNow deploys the App's branch, or ref, and runs the Deployment.
func (s *seam) deployNow(appID, ref string) string {
	s.t.Helper()
	id := s.deploy(appID, ref)
	s.runQueued()
	return id
}

// volumeAt is the Docker volume the App's live container mounts at path,
// failing when it mounts none there.
func (s *seam) volumeAt(appID, path string) string {
	s.t.Helper()
	ctr := s.liveContainer(appID)
	v, ok := s.runtime.mountAt(ctr, path)
	if !ok {
		s.t.Fatalf("the live container %s mounts nothing at %s (mounts: %v)", ctr, path, s.runtime.mountsOf(ctr))
	}
	return v
}

func TestAFileWrittenToAVolumeSurvivesANewDeploymentAndARollback(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.mustAddVolume(app, "/data")
	first := s.deployNow(app, "v1")
	volume := s.volumeAt(app, "/data")
	s.runtime.writeVolume(volume, "uploads")

	s.deployNow(app, "v2")
	if got := s.volumeAt(app, "/data"); got != volume || s.runtime.volume(got) != "uploads" {
		t.Errorf("after a new Deployment /data is volume %s holding %q, want %s holding uploads", got, s.runtime.volume(got), volume)
	}

	if got := s.do(http.MethodPost, "/api/v1/apps/"+app+"/deployments/"+first+"/redeploy", "", withToken(adminToken)); got.status != http.StatusAccepted {
		t.Fatalf("roll back = %d %q, want 202", got.status, got.body)
	}
	s.runQueued()
	if got := s.volumeAt(app, "/data"); got != volume || s.runtime.volume(got) != "uploads" {
		t.Errorf("after a rollback /data is volume %s holding %q, want %s holding uploads", got, s.runtime.volume(got), volume)
	}
}

func (s *seam) patchVolume(appID, volumeID, body string) response {
	s.t.Helper()
	return s.do(http.MethodPatch, "/api/v1/apps/"+appID+"/volumes/"+volumeID, body, withToken(adminToken))
}

func (s *seam) removeVolume(appID, volumeID string) response {
	s.t.Helper()
	return s.do(http.MethodDelete, "/api/v1/apps/"+appID+"/volumes/"+volumeID, "", withToken(adminToken))
}

// listedVolume is one Volume in GET /api/v1/apps/{id}/volumes.
type listedVolume struct {
	ID          string `json:"id"`
	Path        string `json:"path"`
	Removed     bool   `json:"removed"`
	StorageUsed int64  `json:"storage_used"`
}

func (s *seam) volumes(appID string) []listedVolume {
	s.t.Helper()
	got := s.get("/api/v1/apps/"+appID+"/volumes", withToken(adminToken))
	if got.status != http.StatusOK {
		s.t.Fatalf("GET the Volumes = %d %q, want 200", got.status, got.body)
	}
	return decode[[]listedVolume](s.t, got)
}

func TestARemovedVolumesFilesStayUntilTheNextDeploymentIsLive(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	vol := s.mustAddVolume(app, "/data")
	s.deployNow(app, "")
	volume := s.volumeAt(app, "/data")
	s.runtime.writeVolume(volume, "uploads")

	if got := s.removeVolume(app, vol); got.status != http.StatusOK {
		t.Fatalf("remove the Volume = %d %q, want 200", got.status, got.body)
	}
	if got := s.volumes(app); len(got) != 1 || !got[0].Removed {
		t.Fatalf("Volumes after the removal = %+v, want /data, removed", got)
	}
	if s.runtime.volume(volume) != "uploads" {
		t.Fatal("the removal deleted the files before the next Deployment")
	}

	t.Run("a failed Deployment leaves them", func(t *testing.T) {
		s.builder.fail("compile error")
		s.deployNow(app, "")
		if s.runtime.volume(volume) != "uploads" {
			t.Error("a failed Deployment deleted the removed Volume's files")
		}
		if got := s.volumes(app); len(got) != 1 {
			t.Errorf("Volumes after a failed Deployment = %+v, want /data still listed", got)
		}
	})
	t.Run("the next live Deployment deletes them", func(t *testing.T) {
		s.builder.fail("")
		s.deployNow(app, "")
		if ms := s.runtime.mountsOf(s.liveContainer(app)); len(ms) != 0 {
			t.Errorf("the new container mounts %v, want nothing", ms)
		}
		if s.runtime.hasVolume(volume) {
			t.Error("the removed Volume's files are still there after the next Deployment went live")
		}
		if got := s.volumes(app); len(got) != 0 {
			t.Errorf("Volumes after the next Deployment = %+v, want none", got)
		}
	})
}

func TestUndoingARemovalBeforeTheNextDeploymentKeepsTheFiles(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	vol := s.mustAddVolume(app, "/data")
	s.deployNow(app, "")
	volume := s.volumeAt(app, "/data")
	s.runtime.writeVolume(volume, "uploads")
	s.removeVolume(app, vol)

	if got := s.patchVolume(app, vol, `{"removed":false}`); got.status != http.StatusOK {
		t.Fatalf("undo the removal = %d %q, want 200", got.status, got.body)
	}
	s.deployNow(app, "")
	if got := s.volumeAt(app, "/data"); got != volume || s.runtime.volume(got) != "uploads" {
		t.Errorf("after the undo and a Deployment /data is %s holding %q, want %s holding uploads", got, s.runtime.volume(got), volume)
	}
}

// The Deployment building when the removal is undone doesn't mount the
// Volume, but its going live leaves the files for the one after it.
func TestUndoingARemovalWhileTheNextDeploymentBuildsKeepsTheFiles(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	vol := s.mustAddVolume(app, "/data")
	s.deployNow(app, "")
	volume := s.volumeAt(app, "/data")
	s.runtime.writeVolume(volume, "uploads")
	s.removeVolume(app, vol)

	held := s.builder.hold()
	s.deploy(app, "")
	done := s.runQueuedInBackground()
	held.started(t)
	if got := s.patchVolume(app, vol, `{"removed":false}`); got.status != http.StatusOK {
		t.Fatalf("undo the removal = %d %q, want 200", got.status, got.body)
	}
	held.finish()
	<-done

	if s.runtime.volume(volume) != "uploads" {
		t.Fatal("the Deployment that built during the undo deleted the files")
	}
	s.deployNow(app, "")
	if got := s.volumeAt(app, "/data"); got != volume || s.runtime.volume(got) != "uploads" {
		t.Errorf("the Deployment after the undo has /data as %s holding %q, want %s holding uploads", got, s.runtime.volume(got), volume)
	}
}

func TestChangingAVolumesPathServesItsFilesAtTheNewPathFromTheNextDeployment(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	vol := s.mustAddVolume(app, "/data")
	s.deployNow(app, "")
	volume := s.volumeAt(app, "/data")
	s.runtime.writeVolume(volume, "uploads")

	if got := s.patchVolume(app, vol, `{"path":"/srv/uploads"}`); got.status != http.StatusOK {
		t.Fatalf("change the path = %d %q, want 200", got.status, got.body)
	}
	if got := s.volumeAt(app, "/data"); got != volume {
		t.Errorf("before the next Deployment /data is %s, want it still %s", got, volume)
	}
	s.deployNow(app, "")
	if got := s.volumeAt(app, "/srv/uploads"); got != volume || s.runtime.volume(got) != "uploads" {
		t.Errorf("/srv/uploads is %s holding %q, want %s holding uploads", got, s.runtime.volume(got), volume)
	}
}

func TestRenamingOrMovingAnAppKeepsItsVolumes(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.mustAddVolume(app, "/data")
	s.deployNow(app, "")
	volume := s.volumeAt(app, "/data")
	s.runtime.writeVolume(volume, "uploads")
	node, _, _ := s.readyAppNode("node-b")

	if got := s.editApp(app, "web", s.createProjectOn("Elsewhere", node), "Web Two"); got.status != http.StatusOK {
		t.Fatalf("move and rename the App = %d %q, want 200", got.status, got.body)
	}
	s.deployNow(app, "")
	if got := s.volumeAt(app, "/data"); got != volume || s.runtime.volume(got) != "uploads" {
		t.Errorf("after the move /data is %s holding %q, want %s holding uploads", got, s.runtime.volume(got), volume)
	}
}

func TestDeletingAnAppDeletesItsVolumesAndAgainAfterAFailureFinishesTheJob(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.mustAddVolume(app, "/data")
	removed := s.mustAddVolume(app, "/cache")
	s.deployNow(app, "")
	data, cache := s.volumeAt(app, "/data"), s.volumeAt(app, "/cache")
	s.removeVolume(app, removed)

	s.runtime.volumeErr = errors.New("docker isn't answering")
	if got := s.do(http.MethodDelete, "/api/v1/apps/"+app, "", withToken(adminToken)); got.status == http.StatusNoContent {
		t.Fatal("DELETE the App = 204 while Docker can't remove its volumes, want an error")
	}
	s.runtime.volumeErr = nil
	if got := s.do(http.MethodDelete, "/api/v1/apps/"+app, "", withToken(adminToken)); got.status != http.StatusNoContent {
		t.Fatalf("DELETE the App again = %d %q, want 204", got.status, got.body)
	}
	if s.runtime.hasVolume(data) || s.runtime.hasVolume(cache) {
		t.Errorf("after the delete Docker still has %s: %v, %s: %v", data, s.runtime.hasVolume(data), cache, s.runtime.hasVolume(cache))
	}
}

func TestAVolumesPathMustBeACleanAbsolutePathOfItsOwn(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.mustAddVolume(app, "/srv/data")

	for path, status := range map[string]int{
		"data":                 http.StatusBadRequest,
		"/":                    http.StatusBadRequest,
		"/data/":               http.StatusBadRequest,
		"/srv/../etc":          http.StatusBadRequest,
		"/srv/./x":             http.StatusBadRequest,
		"//x":                  http.StatusBadRequest,
		"/proc/x":              http.StatusBadRequest,
		"/sys":                 http.StatusBadRequest,
		"/dev/shm":             http.StatusBadRequest,
		"/x,volume-opt=o=bind": http.StatusBadRequest,
		"/my data":             http.StatusBadRequest,
		"/srv/data":            http.StatusConflict,
		"/srv/data/cache":      http.StatusConflict,
		"/srv":                 http.StatusConflict,
	} {
		if got := s.addVolume(app, path); got.status != status || !strings.Contains(got.body, "path") {
			t.Errorf("add a Volume at %q = %d %q, want %d naming the path", path, got.status, got.body, status)
		}
	}
	s.mustAddVolume(app, "/srv/database") // a sibling with a common prefix is fine

	removed := s.mustAddVolume(app, "/cache")
	s.removeVolume(app, removed)
	if got := s.patchVolume(app, removed, `{"path":"/proc/x"}`); got.status != http.StatusBadRequest {
		t.Errorf("move a removed Volume to /proc/x = %d %q, want 400", got.status, got.body)
	}
}

func TestTheVolumesListReportsTheStorageEachUses(t *testing.T) {
	s := newSeam(t)
	app := s.createApp("web")
	s.mustAddVolume(app, "/data")
	s.mustAddVolume(app, "/cache")
	s.deployNow(app, "")
	s.runtime.writeVolume(s.volumeAt(app, "/data"), "12345")

	got := s.volumes(app)
	if len(got) != 2 || got[0].Path != "/data" || got[0].StorageUsed != 5 || got[1].Path != "/cache" || got[1].StorageUsed != 0 {
		t.Errorf("Volumes = %+v, want /data using 5 bytes, then /cache using none", got)
	}
}
