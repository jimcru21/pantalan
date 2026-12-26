package httpapi_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// pushToMain is GitHub's push payload for a new commit on main of
// github.com/alice/web.
const pushToMain = `{"ref":"refs/heads/main","after":"abc123","repository":{"clone_url":"https://github.com/alice/web.git"}}`

// delivery is a GitHub webhook delivery of event with body, signed with
// secret.
type delivery struct {
	event, body, secret string
	headers             []option
}

// fromApp marks a delivery as sent by the GitHub App appID, as GitHub
// marks every App's deliveries.
func fromApp(appID int64) []option {
	return []option{
		withHeader("X-GitHub-Hook-Installation-Target-Type", "integration"),
		withHeader("X-GitHub-Hook-Installation-Target-ID", strconv.FormatInt(appID, 10)),
	}
}

func (s *seam) deliver(d delivery) response {
	s.t.Helper()
	mac := hmac.New(sha256.New, []byte(d.secret))
	mac.Write([]byte(d.body))
	opts := append([]option{
		withHeader("X-GitHub-Event", d.event),
		withHeader("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil))),
	}, d.headers...)
	return s.do(http.MethodPost, "/webhooks/github", d.body, opts...)
}

// deployments is how many Deployments a push answer says it started.
func deployments(t *testing.T, got response) int {
	t.Helper()
	ids, _ := field(t, got, "deployments").([]any)
	return len(ids)
}

func TestAPushFromAConnectionsAppDeploysEveryAppTrackingTheRepoAndBranch(t *testing.T) {
	s := newSeam(t, withNodeWebhookSecret(""))
	s.connect(withToken(adminToken), aliceApp)
	s.appOn("web", "https://github.com/alice/web")
	s.appOn("web-copy", "https://github.com/Alice/web.git")
	s.appOn("other", "https://github.com/alice/other")

	got := s.deliver(delivery{event: "push", body: pushToMain, secret: aliceApp.WebhookSecret, headers: fromApp(aliceApp.ID)})

	if got.status != http.StatusAccepted || deployments(t, got) != 2 {
		t.Errorf("%d %s, want 202 starting 2 Deployments", got.status, got.body)
	}
}

func TestPushSkipsAppWithExclusiveVolumeOperationWithoutQueuingItLater(t *testing.T) {
	s := newSeam(t)
	busy := s.appOn("web", "https://github.com/alice/web")
	idle := s.appOn("copy", "https://github.com/alice/web")
	release, err := s.deployer.BeginAppVolumeOperation(t.Context(), busy)
	if err != nil {
		t.Fatal(err)
	}
	got := s.deliver(delivery{event: "push", body: pushToMain, secret: nodeWebhookSecret})
	release()
	if got.status != http.StatusAccepted || deployments(t, got) != 1 {
		t.Fatalf("push = %d %s; want 202 starting one Deployment", got.status, got.body)
	}
	s.runQueued()
	deps, err := s.edges.Store.ListDeployments(t.Context(), busy)
	if err != nil || len(deps) != 0 {
		t.Fatalf("busy App Deployments = %+v, %v; want none", deps, err)
	}
	deps, err = s.edges.Store.ListDeployments(t.Context(), idle)
	if err != nil || len(deps) != 1 || deps[0].Ref != "abc123" {
		t.Fatalf("unrelated App Deployments = %+v, %v; want the pushed ref", deps, err)
	}
}

func TestADeliveryFromAnAppIsCheckedOnlyAgainstItsConnectionsSecret(t *testing.T) {
	s := newSeam(t)
	s.connect(withToken(adminToken), aliceApp)
	s.appOn("web", "https://github.com/alice/web")

	tests := []struct {
		name   string
		secret string
		appID  int64
	}{
		{"signed with the Node's secret", nodeWebhookSecret, aliceApp.ID},
		{"signed with another secret", "made-up", aliceApp.ID},
		{"from an App with no Connection, signed with the Node's secret", nodeWebhookSecret, 999},
		{"from an App with no Connection, signed with a Connection's secret", aliceApp.WebhookSecret, 999},
		{"with no App ID", nodeWebhookSecret, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := s.deliver(delivery{event: "push", body: pushToMain, secret: tt.secret, headers: fromApp(tt.appID)})
			if got.status != http.StatusUnauthorized || strings.TrimSpace(got.body) != "invalid signature" {
				t.Errorf("%d %q, want 401 invalid signature", got.status, got.body)
			}
		})
	}
}

func TestAHandAddedRepoWebhookNeedsTheNodesSecret(t *testing.T) {
	t.Run("set", func(t *testing.T) {
		s := newSeam(t)
		s.appOn("web", "https://github.com/alice/web")

		got := s.deliver(delivery{event: "push", body: pushToMain, secret: nodeWebhookSecret})
		if got.status != http.StatusAccepted || deployments(t, got) != 1 {
			t.Errorf("%d %s, want 202 starting 1 Deployment", got.status, got.body)
		}
		if got := s.deliver(delivery{event: "push", body: pushToMain, secret: aliceApp.WebhookSecret}); got.status != http.StatusUnauthorized {
			t.Errorf("signed with another secret: %d %s, want 401", got.status, got.body)
		}
	})
	t.Run("empty", func(t *testing.T) {
		s := newSeam(t, withNodeWebhookSecret(""))
		s.connect(withToken(adminToken), aliceApp)
		s.appOn("web", "https://github.com/alice/web")

		for _, secret := range []string{"", aliceApp.WebhookSecret} {
			got := s.deliver(delivery{event: "push", body: pushToMain, secret: secret})
			if got.status != http.StatusUnauthorized || strings.TrimSpace(got.body) != "invalid signature" {
				t.Errorf("signed with %q: %d %q, want 401 invalid signature", secret, got.status, got.body)
			}
		}
	})
}

func TestEventsOtherThanPushAnswer204OnceSigned(t *testing.T) {
	s := newSeam(t)
	s.connect(withToken(adminToken), aliceApp)
	s.appOn("web", "https://github.com/alice/web")
	body := `{"action":"created","installation":{"id":7}}`

	for _, event := range []string{"installation", "installation_repositories", "ping"} {
		t.Run(event, func(t *testing.T) {
			got := s.deliver(delivery{event: event, body: body, secret: aliceApp.WebhookSecret, headers: fromApp(aliceApp.ID)})
			if got.status != http.StatusNoContent {
				t.Errorf("from the App: %d %s, want 204", got.status, got.body)
			}
			got = s.deliver(delivery{event: event, body: body, secret: nodeWebhookSecret})
			if got.status != http.StatusNoContent {
				t.Errorf("from a repo webhook: %d %s, want 204", got.status, got.body)
			}
			got = s.deliver(delivery{event: event, body: body, secret: "made-up", headers: fromApp(aliceApp.ID)})
			if got.status != http.StatusUnauthorized {
				t.Errorf("badly signed: %d %s, want 401", got.status, got.body)
			}
		})
	}
}
