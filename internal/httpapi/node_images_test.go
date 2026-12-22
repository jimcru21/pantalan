package httpapi_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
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

// The real agents forward the Engine API to this socket. Stopped containers
// are only visible on an all-state read.
func imageEngine(t *testing.T, images []nodeinfo.Image, containers []nodeinfo.Container, listErr bool, intercept ...func(http.ResponseWriter, *http.Request) bool) string {
	t.Helper()
	socket := filepath.Join(shortDir(t), "engine.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, handle := range intercept {
			if handle(w, r) {
				return
			}
		}
		mu.Lock()
		defer mu.Unlock()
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
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/v1.45/images/"):
			id := strings.TrimPrefix(r.URL.Path, "/v1.45/images/")
			i := slices.IndexFunc(images, func(image nodeinfo.Image) bool { return image.ID == id })
			if i < 0 {
				http.NotFound(w, r)
				return
			}
			images = slices.Delete(images, i, i+1)
			json.NewEncoder(w).Encode([]any{})
		default:
			http.NotFound(w, r)
		}
	})}
	go server.Serve(ln)
	t.Cleanup(func() { server.Close() })
	return socket
}

func (s *seam) connectImageEngine(node, secret, name, socket string) {
	s.t.Helper()
	s.startNodeAgent(secret, name, withDocker(socket))
	s.nodeInList(node, fmt.Sprintf(`{"id":%q,"hostname":%q}`, node, name))
}

func deleteImage(t *testing.T, s *seam, node, id string, tags []string, opts ...option) response {
	t.Helper()
	body, err := json.Marshal(map[string][]string{"tags": tags})
	if err != nil {
		t.Fatal(err)
	}
	return s.do(http.MethodDelete, imagesPath(node)+"/"+id, string(body), opts...)
}

func TestDeleteLocalImageRequiresFreshConfirmation(t *testing.T) {
	s := newSeam(t)
	id, secret := s.addAppNode()
	s.connectImageEngine(id, secret, "extra-app", imageEngine(t, []nodeinfo.Image{
		{ID: sharedImageID, RepoTags: []string{"foreign:new"}},
	}, nil, false))

	if got := deleteImage(t, s, id, sharedImageID, []string{"foreign:old"}); got.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated delete = %d %s, want 401", got.status, got.body)
	}
	cred := withSession(s.signedIn())
	for _, tc := range []struct {
		id     string
		tags   []string
		status int
		text   string
	}{
		{sharedImageID, []string{"foreign:old"}, http.StatusConflict, "confirm again"},
		{"sha256:" + strings.Repeat("b", 64), []string{"foreign:new"}, http.StatusConflict, "confirm again"},
		{"foreign:new", []string{"foreign:new"}, http.StatusBadRequest, "full image ID"},
		{sharedImageID, nil, http.StatusBadRequest, "tags"},
	} {
		got := deleteImage(t, s, id, tc.id, tc.tags, cred)
		if got.status != tc.status || !strings.Contains(got.body, tc.text) {
			t.Errorf("delete %s = %d %s, want %d containing %q", tc.id, got.status, got.body, tc.status, tc.text)
		}
	}
}

func TestDeleteLocalImageOnlyChangesTheSelectedNode(t *testing.T) {
	s := newSeam(t)
	cred := withToken(adminToken)
	s.docker.change(func(d *fakeDocker) {
		d.images = []nodeinfo.Image{{ID: sharedImageID, RepoTags: []string{"foreign:first"}}}
	})
	app, secret := s.addAppNode()
	s.connectImageEngine(app, secret, "added-app", imageEngine(t, []nodeinfo.Image{{ID: sharedImageID}}, nil, false))
	build, secret := s.addBuildNode()
	if got := deleteImage(t, s, build, sharedImageID, []string{}, cred); got.status != http.StatusServiceUnavailable || !strings.Contains(got.body, "can't be reached") {
		t.Errorf("delete on a disconnected Build Node = %d %s, want unreachable", got.status, got.body)
	}
	s.connectImageEngine(build, secret, "builder", imageEngine(t, []nodeinfo.Image{{ID: sharedImageID}}, nil, true))
	if got := deleteImage(t, s, build, sharedImageID, []string{}, cred); got.status != http.StatusBadGateway || !strings.Contains(got.body, "containers unavailable") {
		t.Errorf("delete with unreadable Docker = %d %s, want Docker error", got.status, got.body)
	}
	if got := deleteImage(t, s, app, sharedImageID, []string{}, cred); got.status != http.StatusNoContent {
		t.Fatalf("delete untagged image on added App Node = %d %s, want 204", got.status, got.body)
	}
	if got := imagesOf(t, s.get(imagesPath(app), cred), "added-app"); len(got) != 0 {
		t.Errorf("added App Node after delete = %+v, want empty", got)
	}
	if got := imagesOf(t, s.get(imagesPath(domain.FirstNodeID), cred), "node"); len(got) != 1 || got[0].ID != sharedImageID {
		t.Errorf("Pantalan's Node after delete on another Node = %+v, want its copy unchanged", got)
	}
	if got := deleteImage(t, s, domain.FirstNodeID, sharedImageID, []string{"foreign:first"}, cred); got.status != http.StatusNoContent {
		t.Errorf("delete foreign image on Pantalan's Node = %d %s, want 204", got.status, got.body)
	}
}

func TestDeleteLocalImageRefusesBusyAppNodesDuringPullAndStart(t *testing.T) {
	for _, name := range []string{"local", "added"} {
		t.Run(name, func(t *testing.T) {
			s := newSeam(t)
			s.timedSettle = true
			id, rt := domain.FirstNodeID, s.runtime
			if name == "added" {
				id, _, _ = s.readyAppNode("node-b")
				s.onNode(id)
				rt = s.appNode(id)
			}
			cred := withToken(adminToken)
			body := fmt.Sprintf(`{"project_id":%q,"node_id":%q,"name":"worker","build_type":"image","image":"busybox"}`, s.project(), id)
			created := s.do(http.MethodPost, "/api/v1/apps", body, cred)
			if created.status != http.StatusCreated {
				t.Fatalf("create private Image App = %d %s", created.status, created.body)
			}
			app := field(t, created, "id").(string)
			pull := rt.holdPulls()
			dep := s.deploy(app, "")
			done := s.runQueuedInBackground()
			t.Cleanup(pull.finish)
			pull.started(t)
			assertBusy := func(phase string) {
				t.Helper()
				if got := deleteImage(t, s, id, sharedImageID, []string{}, cred); got.status != http.StatusConflict || !strings.Contains(got.body, "try again") {
					t.Errorf("delete during %s = %d %s, want retryable conflict", phase, got.status, got.body)
				}
			}
			assertBusy("pull")
			pull.finish()
			s.waitForDeploymentLog(app, dep, "for the container to keep running")
			s.clock.waitForTimer(t)
			assertBusy("start")
			s.clock.advance(settle)
			<-done
		})
	}
}

func TestDeleteLocalImageRefusesBusyBuildNodeWithoutBlockingAnotherNode(t *testing.T) {
	s := newSeam(t)
	id, _, _ := s.readyBuildNode("builder")
	held := s.nodeBuilder.hold()
	app := s.createApp("worker")
	s.deploy(app, "")
	done := s.runQueuedInBackground()
	t.Cleanup(held.finish)
	held.started(t)
	cred := withToken(adminToken)
	if got := deleteImage(t, s, id, sharedImageID, []string{}, cred); got.status != http.StatusConflict || !strings.Contains(got.body, "try again") {
		t.Errorf("delete during Build Node work = %d %s, want retryable conflict", got.status, got.body)
	}
	s.docker.change(func(d *fakeDocker) { d.images = []nodeinfo.Image{{ID: sharedImageID}} })
	if got := deleteImage(t, s, domain.FirstNodeID, sharedImageID, []string{}, cred); got.status != http.StatusNoContent {
		t.Errorf("delete on independent idle Node = %d %s, want 204", got.status, got.body)
	}
	held.finish()
	<-done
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
	s.connectImageEngine(app, appSecret, "extra-app", appEngine)
	build, buildSecret := s.addBuildNode()
	buildEngine := imageEngine(t, []nodeinfo.Image{
		{ID: sharedImageID, RepoTags: []string{"builder:b", "<none>:<none>"}, Size: 301},
		{ID: sharedImageID, RepoTags: []string{"builder:a", "builder:b"}, Size: 301},
	}, nil, false)
	s.connectImageEngine(build, buildSecret, "builder", buildEngine)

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
		s.connectImageEngine(id, secret, string(role), imageEngine(t, nil, nil, true))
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
	s.connectImageEngine(other, secret, "other", imageEngine(t,
		[]nodeinfo.Image{{ID: sharedImageID, RepoTags: []string{"busybox:latest"}, Size: 101}}, nil, false))
	cred := withToken(adminToken)
	if rows := imagesOf(t, s.get(imagesPath(domain.FirstNodeID), cred), "node"); len(rows) != 1 || rows[0].BlockedBy != "deployment" {
		t.Errorf("the active Deployment should protect its image before it has a container, got %+v", rows)
	}
	if got := deleteImage(t, s, domain.FirstNodeID, sharedImageID, []string{"busybox:latest"}, cred); got.status != http.StatusConflict || !strings.Contains(got.body, "try again") {
		t.Errorf("delete during a pull = %d %s, want retryable conflict", got.status, got.body)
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
	if got := deleteImage(t, s, domain.FirstNodeID, sharedImageID, built, cred); got.status != http.StatusConflict || !strings.Contains(got.body, "try again") {
		t.Errorf("delete during local staging = %d %s, want retryable conflict", got.status, got.body)
	}
	release()
	<-done
	if rows := imagesOf(t, s.get(path, cred), "node"); len(rows) != 1 || rows[0].BlockedBy != "" {
		t.Errorf("the image staged on the first Node should not be needed after the deployment, got %+v", rows)
	}
}
