package httpapi

import "net/http"

// ProjectSettings is the body of PUT /api/v1/projects/{id}: the
// Project's name and Upload limit, both required.
type ProjectSettings struct {
	Name          string `json:"name"`
	UploadLimitMB int    `json:"upload_limit_mb"`
}

// NewProject is the body of POST /api/v1/projects: its name, and the App
// Node it runs on, the Node Pantalan is installed on when empty. Only
// creation sets the App Node.
type NewProject struct {
	Name   string `json:"name"`
	NodeID string `json:"node_id,omitempty"`
}

func (h *handler) listProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := h.deps.Projects.List(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, projects)
}

func (h *handler) createProject(w http.ResponseWriter, r *http.Request) {
	var req NewProject
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	p, err := h.deps.Projects.Create(r.Context(), req.Name, req.NodeID)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusCreated, p)
}

func (h *handler) getProject(w http.ResponseWriter, r *http.Request) {
	p, err := h.deps.Projects.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, p)
}

func (h *handler) saveProjectSettings(w http.ResponseWriter, r *http.Request) {
	var req ProjectSettings
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	p, err := h.deps.Projects.SaveSettings(r.Context(), r.PathValue("id"), req.Name, req.UploadLimitMB)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, p)
}

// deleteProject is refused with a 409 while the Project has Apps.
func (h *handler) deleteProject(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.Projects.Delete(r.Context(), r.PathValue("id")); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
