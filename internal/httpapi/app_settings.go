package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
)

// AppSettings is what an Admin chooses for an App, and the body of
// PUT /api/v1/apps/{id}. ProjectID is required: a different one changes
// membership without changing placement. Branch defaults to "main" and
// BuildType to "dockerfile". Env vars and Domains have their own endpoints,
// and an App's ID and creation time never change.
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
	// Omit to keep the policy, send null to disable, or send an object to enable.
	RateLimit json.RawMessage `json:"rate_limit,omitempty" tstype:"Partial<domain.AppRateLimit> | null"`
	IPBans    *bool           `json:"ip_bans,omitempty"`
}

// CreateAppRequest is the body of POST /api/v1/apps: the settings, and
// optionally the App's first env vars.
type CreateAppRequest struct {
	ProjectID        string            `json:"project_id"`
	NodeID           string            `json:"node_id,omitempty"`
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
	RateLimit        json.RawMessage   `json:"rate_limit,omitempty" tstype:"Partial<domain.AppRateLimit> | null"`
	IPBans           bool              `json:"ip_bans,omitempty"`
}

func (s AppSettings) app() (domain.App, error) {
	policy, err := appRateLimit(s.RateLimit)
	if err != nil {
		return domain.App{}, err
	}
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
		RateLimit:     policy,
	}, nil
}

// CreateAppRequest spells the settings out rather than embedding
// AppSettings, so a decode error names "port", not "AppSettings.port".
func (c CreateAppRequest) app() (domain.App, error) {
	app, err := (AppSettings{
		ProjectID: c.ProjectID, Name: c.Name, RepoURL: c.RepoURL, Branch: c.Branch, BuildType: c.BuildType, Image: c.Image,
		RegistryUsername: c.RegistryUsername, RegistryPassword: c.RegistryPassword,
		Port: c.Port, DockerfilePath: c.DockerfilePath, DockerContext: c.DockerContext, BuildStage: c.BuildStage,
		RateLimit: c.RateLimit,
	}).app()
	app.NodeID, app.Env = c.NodeID, c.Env
	app.IPBans = c.IPBans
	return app, err
}

func appRateLimit(raw json.RawMessage) (*domain.AppRateLimit, error) {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	rate, burst := 20, 60
	input := struct {
		RequestsPerSecond *int `json:"requests_per_second"`
		Burst             *int `json:"burst"`
	}{&rate, &burst}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&input); err != nil {
		return nil, domain.InvalidField("rate_limit", fmt.Sprintf("invalid rate_limit: %v", err))
	}
	if input.RequestsPerSecond == nil || input.Burst == nil {
		return nil, domain.InvalidField("rate_limit", "requests_per_second and burst must be positive integers")
	}
	return &domain.AppRateLimit{RequestsPerSecond: *input.RequestsPerSecond, Burst: *input.Burst}, nil
}

func (h *handler) createApp(w http.ResponseWriter, r *http.Request) {
	var req CreateAppRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	settings, err := req.app()
	if err != nil {
		h.writeError(w, err)
		return
	}
	app, err := h.deps.Apps.Create(r.Context(), settings)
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
	settings, err := req.app()
	if err != nil {
		h.writeError(w, err)
		return
	}
	app, err := h.deps.Apps.Update(r.Context(), r.PathValue("id"), settings, req.RateLimit != nil, req.IPBans)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeApp(w, r, http.StatusOK, app)
}
