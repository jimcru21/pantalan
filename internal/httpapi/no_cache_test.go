package httpapi_test

import (
	"net/http"
	"strings"
	"testing"
)

func TestManualBuildCacheChoiceBelongsToOneDeployment(t *testing.T) {
	s := newSeam(t)
	s.renameNode("node", "local-builder")
	app := s.appOn("web", "https://github.com/alice/web.git")
	const host = "web.example.test"
	s.mustAddDomain(app, host)
	session := withSession(s.signedIn())
	s.builder.writes("builder output\n")
	path := "/api/v1/apps/" + app + "/deployments"
	launch := func(body, ref string, cred option) string {
		t.Helper()
		d := decodeDeployment(t, "deploy", s.do(http.MethodPost, path, body, cred), http.StatusAccepted)
		if d.Status != "queued" || d.Ref != ref {
			t.Fatalf("deploy %s answered %+v, want queued at %s", body, d, ref)
		}
		return d.ID
	}
	check := func(id, mode string) {
		t.Helper()
		inOrder(t, s.plainLog(app, id), "building on the App Node local-builder", "cached build layers: "+mode, "builder output")
	}

	bypass := launch(`{"no_cache":true,"ref":"v1"}`, "v1", withToken(adminToken))
	ordinary := launch("", "main", session)
	omitted := launch(`{"ref":"v2"}`, "v2", withToken(adminToken))
	nullBody := launch(`null`, "main", withToken(adminToken))
	falseMode := launch(`{"no_cache":false}`, "main", withToken(adminToken))
	s.runQueued()
	check(bypass, "bypassed")
	for _, id := range []string{ordinary, omitted, nullBody, falseMode} {
		check(id, "allowed")
	}
	if got := s.deploymentStatus(app, falseMode); got != "live" {
		t.Fatalf("the last Deployment is %s, want live", got)
	}

	retry := decodeDeployment(t, "redeploy", s.redeploy(app, bypass, session), http.StatusAccepted)
	if retry.Ref != "commit-of-v1" {
		t.Fatalf("redeploy ref = %q, want commit-of-v1", retry.Ref)
	}
	s.runQueued()
	check(retry.ID, "allowed")

	pushed := s.deliver(delivery{event: "push", body: pushToMain, secret: nodeWebhookSecret})
	if pushed.status != http.StatusAccepted || deployments(t, pushed) != 1 {
		t.Fatalf("push = %d %q, want 202 with one Deployment", pushed.status, pushed.body)
	}
	automatic := field(t, pushed, "deployments").([]any)[0].(string)
	s.runQueued()
	check(automatic, "allowed")
	live := s.upstreamOf(app, automatic)

	s.builder.fail("compile error")
	failed := launch(`{"no_cache":true}`, "main", session)
	s.runQueued()
	check(failed, "bypassed")
	if got := s.deploymentStatus(app, failed); got != "failed" {
		t.Errorf("the failed Deployment is %s, want failed", got)
	}
	held := s.builder.hold()
	cancelled := launch(`{"no_cache":true}`, "main", session)
	done := s.runQueuedInBackground()
	held.started(t)
	if d := decodeDeployment(t, "cancel", s.cancelDeployment(app, cancelled), http.StatusOK); d.Status != "cancelled" {
		t.Errorf("cancel answered %+v, want cancelled", d)
	}
	<-done
	check(cancelled, "bypassed")
	if got := s.deploymentStatus(app, automatic); got != "live" {
		t.Errorf("the live revision is %s after failure and cancellation, want still live", got)
	}
	if got := s.router.table()[host]; live == "" || got != live {
		t.Errorf("route after failure and cancellation = %q, want the live Deployment's upstream %q", got, live)
	}
}

func TestManualBuildCacheChoiceRejectsNonBooleans(t *testing.T) {
	s := newSeam(t)
	app := s.appOn("web", "https://github.com/alice/web.git")
	path := "/api/v1/apps/" + app + "/deployments"
	admin := withToken(adminToken)
	before := s.get(path, admin)
	for _, body := range []string{
		`{"no_cache":null}`, `{"no_cache":"true"}`, `{"no_cache":1}`,
		`{"no_cache":[]}`, `{"no_cache":{}}`, `{"no_cache":null,"no_cache":true}`,
	} {
		got := s.do(http.MethodPost, path, body, admin)
		if got.status != http.StatusBadRequest || field(t, got, "field") != "no_cache" {
			t.Errorf("deploy %s: %d %q, want 400 identifying no_cache", body, got.status, got.body)
		}
	}
	if after := s.get(path, admin); after.status != http.StatusOK || after.body != before.body {
		t.Errorf("invalid requests changed Deployment history from %q to %q", before.body, after.body)
	}
}

func TestAnImageAppCannotBypassBuildCache(t *testing.T) {
	s := newSeam(t)
	app := s.imageApp("web", "busybox:latest")
	path := "/api/v1/apps/" + app + "/deployments"
	session := withSession(s.signedIn())
	before := s.get(path, session)
	got := s.do(http.MethodPost, path, `{"no_cache":true}`, session)
	if got.status != http.StatusBadRequest || !strings.Contains(got.body, "no_cache") || !strings.Contains(got.body, "Git") {
		t.Errorf("bypass on Image App: %d %q, want 400 explaining no_cache only applies to Git", got.status, got.body)
	}
	if after := s.get(path, session); after.status != http.StatusOK || after.body != before.body {
		t.Errorf("the rejected request changed Deployment history from %q to %q", before.body, after.body)
	}
	got = s.do(http.MethodPost, path, `{"no_cache":false}`, session)
	d := decodeDeployment(t, "deploy Image with no_cache false", got, http.StatusAccepted)
	s.runQueued()
	if log := s.plainLog(app, d.ID); strings.Contains(log, "cached build layers") {
		t.Errorf("an Image pull logs a build cache mode: %s", log)
	}
}
