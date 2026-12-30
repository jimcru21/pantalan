package httpapi_test

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestAutomationProjectAppDeployment(t *testing.T) {
	s := newSeam(t)
	token := withToken(adminToken)
	project := s.createProject("Store")
	created := s.do(http.MethodPost, "/api/v1/apps", fmt.Sprintf(`{"project_id":%q,"name":"web","repo_url":"https://example.test/acme/web.git","port":8080}`, project), token)
	if created.status != http.StatusCreated || field(t, created, "project_id") != project {
		t.Fatalf("POST App = %d %q, want 201 in Project %s", created.status, created.body, project)
	}
	app, _ := field(t, created, "id").(string)
	if app == "" {
		t.Fatalf("POST App = %q, want an ID", created.body)
	}

	const output = "building storefront\n"
	s.builder.writes(output)
	deployments := "/api/v1/apps/" + app + "/deployments"
	queued := decodeDeployment(t, "POST Deployment", s.do(http.MethodPost, deployments, "", token), http.StatusAccepted)
	if queued.ID == "" || queued.AppID != app || queued.Status != "queued" || queued.Ref != "main" || queued.FinishedAt != nil {
		t.Fatalf("POST Deployment = %+v, want a queued Deployment for the App's default branch", queued)
	}
	path := deployments + "/" + queued.ID
	if d := decodeDeployment(t, "GET queued Deployment", s.get(path, token), http.StatusOK); d.ID != queued.ID || d.Status != "queued" {
		t.Fatalf("GET queued Deployment = %+v", d)
	}

	s.runQueued()
	live := decodeDeployment(t, "GET live Deployment", s.get(path, token), http.StatusOK)
	if live.ID != queued.ID || live.AppID != app || live.Status != "live" || live.Commit == "" || live.FinishedAt == nil {
		t.Fatalf("GET live Deployment = %+v, want the same Deployment live with a commit and finish time", live)
	}
	detail := s.get("/api/v1/apps/"+app, token)
	if detail.status != http.StatusOK {
		t.Fatalf("GET App detail = %d %q, want 200", detail.status, detail.body)
	}
	summary, _ := field(t, detail, "deployment_summary").(map[string]any)
	liveAppDeployment, _ := summary["live"].(map[string]any)
	if liveAppDeployment["id"] != queued.ID {
		t.Fatalf("GET App deployment_summary.live = %v, want Deployment %s", liveAppDeployment, queued.ID)
	}

	log := s.get(path+"/log", token)
	if log.status != http.StatusOK || !strings.HasPrefix(log.header.Get("Content-Type"), "text/plain") || !strings.Contains(log.body, output) {
		t.Fatalf("GET Deployment Log = %d %q %q, want plain text with the build output", log.status, log.header.Get("Content-Type"), log.body)
	}

	// A syntactically valid offset beyond EOF is clamped, not rejected or replayed.
	stream := s.stream(path+"/log/stream", token, withHeader("Last-Event-ID", strconv.Itoa(len(log.body)+1)))
	if ev, ok := stream.next(); !ok || ev.event != "done" || ev.data != "live" {
		t.Fatalf("reconnect beyond EOF = %+v (open: %v), want only done: live", ev, ok)
	}
	stream.ended()
}
