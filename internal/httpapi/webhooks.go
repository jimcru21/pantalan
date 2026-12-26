package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

type githubPush struct {
	Ref        string `json:"ref"`
	After      string `json:"after"`
	Deleted    bool   `json:"deleted"`
	Repository struct {
		CloneURL string `json:"clone_url"`
	} `json:"repository"`
}

// githubWebhook deploys every app tracking the pushed branch. A delivery
// from a GitHub App ("integration") must be signed with the secret of the
// GitHub Connection that has that App; any other, a hook added to a repo
// by hand, with the Node's secret.
// TODO: GitLab/Gitea/Forgejo payloads.
func (h *handler) githubWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		h.writeError(w, fmt.Errorf("%w: %w", domain.ErrInvalid, err))
		return
	}
	secret := h.deps.WebhookSecret
	if r.Header.Get("X-GitHub-Hook-Installation-Target-Type") == "integration" {
		secret = "" // no Connection's App: refused, never the Node's secret
		if appID, err := strconv.ParseInt(r.Header.Get("X-GitHub-Hook-Installation-Target-ID"), 10, 64); err == nil {
			if secret, err = h.deps.GitHub.WebhookSecret(r.Context(), appID); err != nil {
				h.writeError(w, err)
				return
			}
		}
	}
	if !validSignature(secret, body, r.Header.Get("X-Hub-Signature-256")) {
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	}
	if r.Header.Get("X-GitHub-Event") != "push" {
		w.WriteHeader(http.StatusNoContent) // ping and events we don't handle
		return
	}

	var push githubPush
	if err := json.Unmarshal(body, &push); err != nil {
		h.writeError(w, fmt.Errorf("%w: %w", domain.ErrInvalid, err))
		return
	}
	branch, isBranch := strings.CutPrefix(push.Ref, "refs/heads/")
	if !isBranch || push.Deleted {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	apps, err := h.deps.Apps.FindByRepo(r.Context(), push.Repository.CloneURL, branch)
	if err != nil {
		h.writeError(w, err)
		return
	}
	ids := make([]string, 0, len(apps))
	for _, app := range apps {
		dep, err := h.deps.Deployer.StartFromPush(r.Context(), app.ID, push.After)
		if errors.Is(err, service.ErrAppVolumeOperation) || errors.Is(err, service.ErrVolumeSetReconcile) ||
			errors.Is(err, service.ErrVolumeSourceFenced) || errors.Is(err, service.ErrVolumeRestoreNeedsDeployment) {
			continue // accept the push, without deploying this App later
		}
		if err != nil {
			h.writeError(w, err)
			return
		}
		ids = append(ids, dep.ID)
	}
	h.writeJSON(w, http.StatusAccepted, map[string][]string{"deployments": ids})
}

// validSignature checks GitHub's "sha256=<hex hmac>" header. An empty secret
// rejects everything, so webhooks are off until one is configured.
func validSignature(secret string, body []byte, header string) bool {
	if secret == "" {
		return false
	}
	sig, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return false
	}
	got, err := hex.DecodeString(sig)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}
