package httpapi_test

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodeinfo"
)

func imagesPath(node string) string { return "/api/v1/nodes/" + node + "/images" }

const sharedImageID = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

type imageRow struct {
	ID        string   `json:"id"`
	Tags      []string `json:"tags"`
	SizeBytes int64    `json:"size_bytes"`
	BlockedBy string   `json:"blocked_by"`
}

func imagesOf(t *testing.T, got response, nodeName string) []imageRow {
	t.Helper()
	var body struct {
		NodeName string     `json:"node_name"`
		Images   []imageRow `json:"images"`
	}
	if got.status != http.StatusOK || json.Unmarshal([]byte(got.body), &body) != nil || body.NodeName != nodeName || body.Images == nil {
		t.Fatalf("read images = %d %s, want inventory array on %q", got.status, got.body, nodeName)
	}
	return body.Images
}

// The real agents forward the Engine API to this socket. Nothing but inventory
// reads can succeed, and stopped containers are only visible on an all-state read.
func imageEngine(t *testing.T, images []nodeinfo.Image, containers []nodeinfo.Container, listErr bool) string {
	t.Helper()
	socket := filepath.Join(shortDir(t), "engine.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/_ping":
			w.Header().Set("Api-Version", "1.45")
		case r.Method == "GET" && r.URL.Path == "/v1.45/images/json" && r.URL.Query().Get("all") == "1":
			json.NewEncoder(w).Encode(images)
		case r.Method == "GET" && r.URL.Path == "/v1.45/containers/json" && r.URL.Query().Get("all") == "1":
			if listErr {
				http.Error(w, `{"message":"containers unavailable"}`, http.StatusInternalServerError)
				return
			}
			json.NewEncoder(w).Encode(containers)
		default:
			http.NotFound(w, r)
		}
	})}
	go server.Serve(ln)
	t.Cleanup(func() { server.Close() })
	return socket
}

func TestNodeImagesAreAuthenticatedAndIsolatedByNode(t *testing.T) {
	s := newSeam(t)
	first := imagesPath(domain.FirstNodeID)
	if got := s.get(first); got.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated inventory = %d %s, want 401", got.status, got.body)
	}
	password := s.adminPassword()
	session := withSession(sessionCookie(t, s.signIn("alice", password)).Value)
	s.docker.change(func(d *fakeDocker) {
		d.images = []nodeinfo.Image{{ID: sharedImageID, RepoTags: []string{"first:only"}, Size: 101}}
	})
	app, appSecret := s.addAppNode()
	appEngine := imageEngine(t, []nodeinfo.Image{{ID: sharedImageID, Size: 201}},
		[]nodeinfo.Container{{ID: "foreign", Image: "old:tag", ImageID: sharedImageID, State: "exited"}}, false)
	s.startNodeAgent(appSecret, "extra-app", withDocker(appEngine)).waitConnectedAs(pantalanVersion)
	build, buildSecret := s.addBuildNode()
	buildEngine := imageEngine(t, []nodeinfo.Image{
		{ID: sharedImageID, RepoTags: []string{"builder:b", "<none>:<none>"}, Size: 301},
		{ID: sharedImageID, RepoTags: []string{"builder:a", "builder:b"}, Size: 301},
	}, nil, false)
	s.startNodeAgent(buildSecret, "builder", withDocker(buildEngine)).waitConnectedAs(pantalanVersion)

	for _, tc := range []struct {
		path, name string
		cred       option
		want       imageRow
	}{
		{first, "node", session, imageRow{sharedImageID, []string{"first:only"}, 101, ""}},
		{imagesPath(app), "extra-app", withToken(adminToken), imageRow{sharedImageID, []string{}, 201, "container"}},
		{imagesPath(build), "builder", session, imageRow{sharedImageID, []string{"builder:a", "builder:b"}, 301, ""}},
	} {
		if got := imagesOf(t, s.get(tc.path, tc.cred), tc.name); !reflect.DeepEqual(got, []imageRow{tc.want}) {
			t.Errorf("inventory on %s = %+v, want %+v", tc.name, got, tc.want)
		}
	}
	for _, state := range []string{"created", "running", "paused", "restarting", "removing", "dead"} {
		s.docker.change(func(d *fakeDocker) {
			d.summary.Containers = []nodeinfo.Container{{ImageID: sharedImageID, State: state}}
		})
		if rows := imagesOf(t, s.get(first, session), "node"); len(rows) != 1 || rows[0].BlockedBy != "container" {
			t.Errorf("container %s should block the image, got %+v", state, rows)
		}
	}
}

func TestNodeImagesDistinguishEmptyUnreachableAndReadError(t *testing.T) {
	s := newSeam(t)
	cred := withToken(adminToken)
	first := imagesPath(domain.FirstNodeID)
	if images := imagesOf(t, s.get(first, cred), "node"); len(images) != 0 {
		t.Fatalf("empty engine = %+v", images)
	}
	for _, role := range []domain.NodeRole{domain.NodeRoleApp, domain.NodeRoleBuild} {
		id, secret := s.addNodeOf(role)
		if got := s.get(imagesPath(id), cred); got.status != http.StatusServiceUnavailable || !strings.Contains(got.body, "can't be reached") {
			t.Errorf("disconnected %s = %d %s, want 503 and a reachability reason", role, got.status, got.body)
		}
		s.startNodeAgent(secret, string(role), withDocker(imageEngine(t, nil, nil, true))).waitConnectedAs(pantalanVersion)
		if got := s.get(imagesPath(id), cred); got.status != http.StatusInternalServerError {
			t.Errorf("%s with unreadable Docker = %d %s, want 500", role, got.status, got.body)
		}
	}
	s.docker.change(func(d *fakeDocker) { d.down = errors.New("Docker unavailable") })
	if got := s.get(first, cred); got.status != http.StatusInternalServerError {
		t.Errorf("first Node with unreadable Docker = %d %s, want 500", got.status, got.body)
	}
	if got := s.get(imagesPath("other"), cred); got.status != http.StatusNotFound {
		t.Errorf("unknown Node = %d %s, want 404", got.status, got.body)
	}
}

func TestNodeImagesProtectAnActiveDeploymentBeforeContainerCreation(t *testing.T) {
	s := newSeam(t)
	pull := s.runtime.holdPulls()
	t.Cleanup(pull.finish)
	app := s.imageApp("worker", "busybox")
	s.deploy(app, "")
	done := s.runQueuedInBackground()
	pull.started(t)
	s.docker.change(func(d *fakeDocker) {
		d.images = []nodeinfo.Image{{ID: sharedImageID, RepoTags: []string{"busybox:latest"}, Size: 101}}
	})
	other, secret := s.addAppNode()
	s.startNodeAgent(secret, "other", withDocker(imageEngine(t,
		[]nodeinfo.Image{{ID: sharedImageID, RepoTags: []string{"busybox:latest"}, Size: 101}}, nil, false))).waitConnectedAs(pantalanVersion)
	cred := withToken(adminToken)
	if rows := imagesOf(t, s.get(imagesPath(domain.FirstNodeID), cred), "node"); len(rows) != 1 || rows[0].BlockedBy != "deployment" {
		t.Errorf("the active Deployment should protect its image before it has a container, got %+v", rows)
	}
	if rows := imagesOf(t, s.get(imagesPath(other), cred), "other"); len(rows) != 1 || rows[0].BlockedBy != "" {
		t.Errorf("the same image on another Node should be eligible, got %+v", rows)
	}
	pull.finish()
	<-done
}

func TestNodeImagesProtectALocallyBuiltImageUntilItIsTransferred(t *testing.T) {
	s := newSeam(t)
	_, upgrade := s.refreshingNodeB()
	release := sync.OnceFunc(func() { close(upgrade.release) })
	t.Cleanup(release)
	app := s.createApp("shop")
	dep := s.deploy(app, "")
	done := s.runQueuedInBackground()
	s.waitForDeploymentLog(app, dep, nodeBToBeUpToDate)

	built := s.runtime.images()
	if len(built) != 1 {
		t.Fatalf("images staged for transfer = %v, want one", built)
	}
	s.docker.change(func(d *fakeDocker) {
		d.images = []nodeinfo.Image{{ID: sharedImageID, RepoTags: built, Size: 101}}
	})
	path, cred := imagesPath(domain.FirstNodeID), withToken(adminToken)
	if rows := imagesOf(t, s.get(path, cred), "node"); len(rows) != 1 || rows[0].BlockedBy != "deployment" {
		t.Errorf("the staged image should still be needed, got %+v", rows)
	}
	release()
	<-done
	if rows := imagesOf(t, s.get(path, cred), "node"); len(rows) != 1 || rows[0].BlockedBy != "" {
		t.Errorf("the image staged on the first Node should not be needed after the deployment, got %+v", rows)
	}
}
