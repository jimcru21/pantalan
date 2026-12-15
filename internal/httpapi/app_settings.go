package httpapi

import (
	"cmp"
	"context"
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
)

// AppSettings is what an Admin chooses for an App, and the body of
// PUT /api/v1/apps/{id}. ProjectID is required: a different one moves
// the App. Branch defaults to "main" and BuildType to
// "dockerfile". Env vars and Domains have their own endpoints, and an
// App's ID and creation time never change.
type AppSettings struct {
	ProjectID string           `json:"project_id"`
	Name      string           `json:"name"`
	RepoURL   string           `json:"repo_url"`
	Branch    string           `json:"branch,omitempty"`
	BuildType domain.BuildType `json:"build_type,omitempty" tstype:"domain.BuildType"`
	Image     string           `json:"image,omitempty"` // the Source of an App whose build_type is image
	// The registry login an Image App pulls with, both or neither. The
	// password is write-only: on update, an absent or empty one keeps the
	// saved password, and an empty username removes both.
	RegistryUsername string `json:"registry_username,omitempty"`
	RegistryPassword string `json:"registry_password,omitempty"`
	Port             int    `json:"port"`
	// The Dockerfile build's settings; see domain.App.
	DockerfilePath string `json:"dockerfile_path,omitempty"`
	DockerContext  string `json:"docker_context,omitempty"`
	BuildStage     string `json:"build_stage,omitempty"`
	// The App's Limits, each absent or null for none; see domain.App. They
	// take effect on the next Deployment, and only an update sets them.
	CPULimit      *float64 `json:"cpu_limit,omitempty"`
	MemoryLimitMB *int64   `json:"memory_limit_mb,omitempty"`
}

// CreateAppRequest is the body of POST /api/v1/apps: the settings, and
// optionally the App's first env vars.
type CreateAppRequest struct {
	ProjectID        string            `json:"project_id"`
	Name             string            `json:"name"`
	RepoURL          string            `json:"repo_url"`
	Branch           string            `json:"branch,omitempty"`
	BuildType        domain.BuildType  `json:"build_type,omitempty" tstype:"domain.BuildType"`
	Image            string            `json:"image,omitempty"`
	RegistryUsername string            `json:"registry_username,omitempty"`
	RegistryPassword string            `json:"registry_password,omitempty"`
	Port             int               `json:"port"`
	DockerfilePath   string            `json:"dockerfile_path,omitempty"`
	DockerContext    string            `json:"docker_context,omitempty"`
	BuildStage       string            `json:"build_stage,omitempty"`
	Env              map[string]string `json:"env,omitempty"`
}

func (s AppSettings) app() domain.App {
	return domain.App{
		ProjectID: s.ProjectID,
		Name:      s.Name,
		RepoURL:   s.RepoURL,
		Branch:    s.Branch,
		BuildType: s.BuildType,
		Image:     s.Image,

		RegistryUsername: s.RegistryUsername,
		RegistryPassword: s.RegistryPassword,
		Port:             s.Port,

		DockerfilePath: s.DockerfilePath,
		DockerContext:  s.DockerContext,
		BuildStage:     s.BuildStage,

		CPULimit:      s.CPULimit,
		MemoryLimitMB: s.MemoryLimitMB,
	}
}

// CreateAppRequest spells the settings out rather than embedding
// AppSettings, so a decode error names "port", not "AppSettings.port".
func (c CreateAppRequest) app() domain.App {
	app := AppSettings{
		ProjectID: c.ProjectID, Name: c.Name, RepoURL: c.RepoURL, Branch: c.Branch, BuildType: c.BuildType, Image: c.Image,
		RegistryUsername: c.RegistryUsername, RegistryPassword: c.RegistryPassword,
		Port: c.Port, DockerfilePath: c.DockerfilePath, DockerContext: c.DockerContext, BuildStage: c.BuildStage,
	}.app()
	app.Env = c.Env
	return app
}

func (h *handler) createApp(w http.ResponseWriter, r *http.Request) {
	var req CreateAppRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	app, err := h.deps.Apps.Create(r.Context(), req.app())
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeApp(w, r, http.StatusCreated, app)
}

// updateApp changes an App's settings. It never starts a Deployment.
func (h *handler) updateApp(w http.ResponseWriter, r *http.Request) {
	var req AppSettings
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	before, err := h.deps.Apps.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	app, err := h.deps.Apps.Update(r.Context(), before.ID, req.app())
	if err != nil {
		h.writeError(w, err)
		return
	}
	state, err := h.deps.Deployer.State(r.Context(), app)
	if err != nil {
		h.writeError(w, err)
		return
	}
	out := UpdatedApp{App: appOf(app, state)}
	out.PublicIP = h.publicIPOf(r.Context(), app.ProjectID)
	if app.ProjectID != before.ProjectID {
		out.MovedToPublicIP = h.movedToPublicIP(r.Context(), before.ProjectID, app.ProjectID)
	}
	h.writeJSON(w, http.StatusOK, out)
}

// movedToPublicIP is the Public IP of the App Node of the Project with ID
// to, when it isn't that of the Project with ID from; else "".
func (h *handler) movedToPublicIP(ctx context.Context, from, to string) string {
	before, err := h.deps.Projects.Get(ctx, from)
	if err != nil {
		return ""
	}
	after, err := h.deps.Projects.Get(ctx, to)
	if err != nil || after.NodeID == before.NodeID {
		return ""
	}
	return h.publicIPOf(ctx, to)
}

// publicIPOf is the Public IP of the App Node of the Project with ID id,
// "" while it is unknown.
func (h *handler) publicIPOf(ctx context.Context, id string) string {
	p, err := h.deps.Projects.Get(ctx, id)
	if err != nil {
		return ""
	}
	n, err := h.deps.Nodes.Get(ctx, cmp.Or(p.NodeID, domain.FirstNodeID))
	if err != nil {
		return ""
	}
	item, _ := h.nodeItem(ctx, n)
	return item.PublicIP
}
