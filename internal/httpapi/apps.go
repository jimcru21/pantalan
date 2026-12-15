package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"

	"github.com/pantalan/pantalan/internal/domain"
)

// listApps lists every App, or with ?project_id= only that Project's.
func (h *handler) listApps(w http.ResponseWriter, r *http.Request) {
	apps, err := h.deps.Apps.List(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	if project := r.URL.Query().Get("project_id"); project != "" {
		apps = slices.DeleteFunc(apps, func(a domain.App) bool { return a.ProjectID != project })
	}
	dbs, err := h.deps.Databases.List(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	latest, err := h.deps.Deployer.Latest(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	live, err := h.deps.Deployer.LiveApps(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	items := make([]AppListItem, len(apps))
	for i, app := range apps {
		var newest *domain.Deployment
		if dep, ok := latest[app.ID]; ok {
			newest = &dep
		}
		items[i] = AppListItem{App: appOf(app, app.State(newest, live[app.ID])), Links: domain.Links(app, apps, dbs), LatestDeployment: newest}
	}
	h.writeJSON(w, http.StatusOK, items)
}

func (h *handler) getApp(w http.ResponseWriter, r *http.Request) {
	app, err := h.deps.Apps.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeApp(w, r, http.StatusOK, app)
}

// writeApp answers app as every App response shows it, with its state
// worked out now.
func (h *handler) writeApp(w http.ResponseWriter, r *http.Request, status int, app domain.App) {
	state, err := h.deps.Deployer.State(r.Context(), app)
	if err != nil {
		h.writeError(w, err)
		return
	}
	out := appOf(app, state)
	out.PublicIP = h.publicIPOf(r.Context(), app.ProjectID)
	h.writeJSON(w, status, out)
}

// appAction answers the App, as GET does, once action on the App with
// the path's ID is done: its Stop, Start or Restart.
func (h *handler) appAction(action func(ctx context.Context, id string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := action(r.Context(), r.PathValue("id")); err != nil {
			h.writeError(w, err)
			return
		}
		h.getApp(w, r)
	}
}

// deleteApp removes the App, what it left on the Node and its
// Deployments. It is refused with a 409 while a Deployment of it runs.
func (h *handler) deleteApp(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.Deployer.DeleteApp(r.Context(), r.PathValue("id")); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// errAppNotRunning is a conflict: the App has no live Deployment, or its
// container isn't running.
var errAppNotRunning = fmt.Errorf("%w: the App isn't running", domain.ErrConflict)

// appStats answers the memory and CPU of the App's live Deployment's
// container, read as the Database's are.
func (h *handler) appStats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	deps, err := h.deps.Deployer.List(ctx, r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	live := slices.IndexFunc(deps, func(d domain.Deployment) bool { return d.Status == domain.DeploymentLive })
	if live < 0 {
		h.writeError(w, errAppNotRunning)
		return
	}
	n := h.readNode(ctx)
	if n.dockerErr != nil {
		h.dockerUnreachable(w, n.dockerErr)
		return
	}
	for _, c := range n.docker.Containers {
		if c.Labels[domain.DeploymentLabel] != deps[live].ID || !c.Running() {
			continue
		}
		if s, ok := h.deps.Docker.Stats(ctx, n.docker.APIVersion, []string{c.ID})[c.ID]; ok {
			h.writeJSON(w, http.StatusOK, containerStats(s))
			return
		}
	}
	h.writeError(w, errAppNotRunning)
}

func (h *handler) listDeployments(w http.ResponseWriter, r *http.Request) {
	deps, err := h.deps.Deployer.List(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, deps)
}

// getDeployment reads one Deployment under its App, so its page and its
// status polling need nothing but the address.
func (h *handler) getDeployment(w http.ResponseWriter, r *http.Request) {
	dep, err := h.deps.Deployer.Get(r.Context(), r.PathValue("id"), r.PathValue("deploymentID"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, dep)
}

// deploy queues a deployment. The body is optional: {"ref": "<branch|tag|sha>"}.
func (h *handler) deploy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Ref string `json:"ref"`
	}
	if err := decodeJSON(w, r, &req); err != nil && !errors.Is(err, io.EOF) {
		h.writeError(w, err)
		return
	}
	dep, err := h.deps.Deployer.Start(r.Context(), r.PathValue("id"), req.Ref)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusAccepted, dep)
}

// redeploy queues a new Deployment of an earlier Deployment's commit: a
// rollback. It takes no body.
func (h *handler) redeploy(w http.ResponseWriter, r *http.Request) {
	dep, err := h.deps.Deployer.Redeploy(r.Context(), r.PathValue("id"), r.PathValue("deploymentID"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusAccepted, dep)
}
