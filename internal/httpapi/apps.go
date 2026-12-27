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
	items := make([]AppListItem, len(apps))
	for i, app := range apps {
		facts := latest[app.ID]
		app.RunState = facts.RunState
		items[i] = AppListItem{App: appOf(app, app.State(facts.Newest, facts.HasLive)), Links: domain.Links(app, apps, dbs), LatestDeployment: facts.Newest}
		if node := h.deps.Serving.Node(r.Context(), app); node != app.NodeID {
			items[i].ServingNodeID = node
		}
	}
	h.writeJSON(w, http.StatusOK, items)
}

func (h *handler) getApp(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	app, err := h.deps.Apps.Get(ctx, r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	current, err := h.deps.Deployer.Current(ctx, app.ID)
	if err != nil {
		h.writeError(w, err)
		return
	}
	var newest *domain.Deployment
	if len(current.Recent) > 0 {
		newest = &current.Recent[0]
	}
	app.RunState = current.RunState
	out := appOf(app, app.State(newest, current.Live != nil))
	out.DeploymentSummary = &current
	servingNode := h.deps.Serving.Node(ctx, app)
	out.ServingPublicIP = h.deps.AppNodes.PublicIP(ctx, servingNode)
	out.PublicIP = out.ServingPublicIP
	if app.NodeID != servingNode {
		out.ServingNodeID = servingNode
		out.PublicIP = h.deps.AppNodes.PublicIP(ctx, app.NodeID)
	}
	h.writeJSON(w, http.StatusOK, out)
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
	out.PublicIP = h.deps.AppNodes.PublicIP(r.Context(), app.NodeID)
	if node := h.deps.Serving.Node(r.Context(), app); node != app.NodeID {
		out.ServingNodeID = node
	}
	h.writeJSON(w, status, out)
}

func (h *handler) moveApp(w http.ResponseWriter, r *http.Request) {
	var req MoveAppRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	id := r.PathValue("id")
	queued, err := h.deps.Deployer.MoveApp(r.Context(), id, req.NodeID)
	if err != nil {
		h.writeError(w, err)
		return
	}
	app, err := h.deps.Apps.Get(r.Context(), id)
	if err != nil {
		h.writeError(w, err)
		return
	}
	status := http.StatusOK
	if queued {
		status = http.StatusAccepted
	}
	h.writeApp(w, r, status, app)
}

// appAction answers the App, as GET does, once action on the App with
// the path's ID is done: its Stop, Start or Restart.
func (h *handler) appAction(action func(ctx context.Context, id string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := action(r.Context(), r.PathValue("id")); err != nil {
			h.writeError(w, err)
			return
		}
		app, err := h.deps.Apps.Get(r.Context(), r.PathValue("id"))
		if err != nil {
			h.writeError(w, err)
			return
		}
		h.writeApp(w, r, http.StatusOK, app)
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
	dep, live, err := h.deps.Deployer.Live(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	if !live {
		h.writeError(w, errAppNotRunning)
		return
	}
	h.writeContainerStats(w, r, dep.NodeID, domain.DeploymentLabel, dep.ID, errAppNotRunning)
}

// writeContainerStats answers the memory and CPU of the running
// container labelled label=value on App Node node, notRunning when none
// runs there.
func (h *handler) writeContainerStats(w http.ResponseWriter, r *http.Request, node, label, value string, notRunning error) {
	ctx := r.Context()
	_, d, err := h.deps.AppNodes.Docker(ctx, node)
	if err != nil {
		h.writeError(w, err)
		return
	}
	u, ok, err := d.Usage.ReadContainer(ctx, label, value)
	switch {
	case err != nil:
		h.dockerUnreachable(w, err)
	case !ok:
		h.writeError(w, notRunning)
	default:
		h.writeJSON(w, http.StatusOK, &ContainerStats{MemoryUsed: u.MemoryUsed, MemoryLimit: u.MemoryLimit, CPU: u.CPU})
	}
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

// deployNoCache defaults to false when omitted, but an explicit value must be a boolean.
type deployNoCache bool

func (b *deployNoCache) UnmarshalJSON(data []byte) error {
	switch string(data) {
	case "true":
		*b = true
	case "false":
		*b = false
	default:
		return domain.InvalidField("no_cache", "no_cache must be true or false")
	}
	return nil
}

// deploy queues a Deployment, optionally overriding the ref or bypassing build cache.
func (h *handler) deploy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Ref     string        `json:"ref"`
		NoCache deployNoCache `json:"no_cache"`
	}
	if err := decodeJSON(w, r, &req); err != nil && !errors.Is(err, io.EOF) {
		h.writeError(w, err)
		return
	}
	dep, err := h.deps.Deployer.Start(r.Context(), r.PathValue("id"), req.Ref, bool(req.NoCache))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusAccepted, dep)
}

// redeploy queues a rebuild of an earlier Git commit or a pull of an earlier Image digest.
func (h *handler) redeploy(w http.ResponseWriter, r *http.Request) {
	dep, err := h.deps.Deployer.Redeploy(r.Context(), r.PathValue("id"), r.PathValue("deploymentID"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusAccepted, dep)
}

func (h *handler) rollbackDeployment(w http.ResponseWriter, r *http.Request) {
	dep, err := h.deps.Deployer.Rollback(r.Context(), r.PathValue("id"), r.PathValue("deploymentID"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusAccepted, dep)
}

// cancelDeployment cancels a queued or building Deployment, answering
// with it once it has ended. It takes no body.
func (h *handler) cancelDeployment(w http.ResponseWriter, r *http.Request) {
	dep, err := h.deps.Deployer.Cancel(r.Context(), r.PathValue("id"), r.PathValue("deploymentID"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, dep)
}
