package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/sessioncookie"
)

// GitHubConnection is how every answer shows a GitHub Connection: never
// its private key or webhook secret. RepositoriesURL is where on GitHub
// the Admin chooses the repos it can read: the installation's settings,
// or installing the App when it isn't installed yet.
type GitHubConnection struct {
	domain.GitHubConnection `tstype:",extends"`
	RepositoriesURL         string `json:"repositories_url"`
}

func connectionOf(c domain.GitHubConnection) GitHubConnection {
	repos := c.InstallationURL
	if c.InstallationID == 0 {
		repos = c.AppURL + "/installations/new"
	}
	return GitHubConnection{GitHubConnection: c, RepositoriesURL: repos}
}

// GitHubManifestRequest is POST /api/v1/github-connections/manifests'
// body. Organization is empty for the GitHub user's own account;
// DashboardURL is the browser's origin, which GitHub returns to.
type GitHubManifestRequest struct {
	Organization string `json:"organization,omitempty"`
	DashboardURL string `json:"dashboard_url"`
}

// GitHubManifestOffer is the manifest to post, as the form field
// "manifest", to PostURL, which carries State.
type GitHubManifestOffer struct {
	PostURL  string                `json:"post_url"`
	Manifest domain.GitHubManifest `json:"manifest"`
	State    string                `json:"state"`
}

// ConnectGitHubRequest is POST /api/v1/github-connections' body: what
// GitHub returned to /github-connections/created.
type ConnectGitHubRequest struct {
	Code  string `json:"code"`
	State string `json:"state"`
}

// GitHubWebhookURLRequest is PUT
// /api/v1/github-connections/{id}/webhook-url's body: the browser's
// origin, where the Connection's App sends pushes from now on.
type GitHubWebhookURLRequest struct {
	DashboardURL string `json:"dashboard_url"`
}

// caller is who a manifest's state is bound to: the browser's session, or
// the Admin Token, which has none.
func caller(r *http.Request) string {
	if r.Header.Get("Authorization") != "" {
		return "admin-token"
	}
	return "session:" + sessioncookie.Token(r)
}

func (h *handler) listGitHubConnections(w http.ResponseWriter, r *http.Request) {
	conns, err := h.deps.GitHub.List(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	out := make([]GitHubConnection, len(conns))
	for i, c := range conns {
		out[i] = connectionOf(c)
	}
	h.writeJSON(w, http.StatusOK, out)
}

func (h *handler) gitHubManifest(w http.ResponseWriter, r *http.Request) {
	var req GitHubManifestRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	postURL, m, state, err := h.deps.GitHub.Manifest(caller(r), req.Organization, req.DashboardURL)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, GitHubManifestOffer{PostURL: postURL, Manifest: m, State: state})
}

func (h *handler) connectGitHub(w http.ResponseWriter, r *http.Request) {
	var req ConnectGitHubRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	c, err := h.deps.GitHub.Connect(r.Context(), caller(r), req.Code, req.State)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusCreated, connectionOf(c))
}

func (h *handler) setGitHubWebhookURL(w http.ResponseWriter, r *http.Request) {
	var req GitHubWebhookURLRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	c, err := h.deps.GitHub.SetWebhookURL(r.Context(), r.PathValue("id"), req.DashboardURL)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, connectionOf(c))
}

func (h *handler) listGitHubRepositories(w http.ResponseWriter, r *http.Request) {
	repos, err := h.deps.GitHub.Repositories(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, repos)
}

func (h *handler) listGitHubBranches(w http.ResponseWriter, r *http.Request) {
	branches, err := h.deps.GitHub.Branches(r.Context(), r.PathValue("id"), r.PathValue("owner"), r.PathValue("repo"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, branches)
}

func (h *handler) deleteGitHubConnection(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.GitHub.Delete(r.Context(), r.PathValue("id")); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
