package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
)

type ConfirmTemplateSetupRequest struct {
	Identity      domain.TemplateReviewIdentity           `json:"identity"`
	Name          string                                  `json:"name,omitempty"`  // Single App without a declared name input.
	Names         map[string]string                       `json:"names,omitempty"` // Overrides keyed by declared App name.
	Inputs        map[string]string                       `json:"inputs"`
	DomainOptions map[string]domain.TemplateDomainOptions `json:"domain_options,omitempty" tstype:"{ [key: string]: domain.TemplateDomainOptions }"`
	ExtraEnv      map[string][]domain.TemplateEnvEntry    `json:"extra_env,omitempty" tstype:"{ [key: string]: domain.TemplateEnvEntry[] }"`
}

func (h *handler) confirmTemplateSetup(w http.ResponseWriter, r *http.Request) {
	var req ConfirmTemplateSetupRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, domain.InvalidField("", "Invalid Template Setup confirmation."))
		return
	}
	setup, err := h.deps.TemplateSetups.Confirm(r.Context(), r.PathValue("id"), r.PathValue("setup"), req.Identity, req.Name, req.Names, req.Inputs, req.DomainOptions, req.ExtraEnv)
	if err != nil {
		h.writeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.writeJSON(w, http.StatusAccepted, setup)
}

func (h *handler) listTemplateSetups(w http.ResponseWriter, r *http.Request) {
	setups, err := h.deps.TemplateSetups.List(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, setups)
}

func (h *handler) getTemplateSetup(w http.ResponseWriter, r *http.Request) {
	setup, err := h.deps.TemplateSetups.Get(r.Context(), r.PathValue("id"), r.PathValue("setup"))
	h.writeTemplateSetup(w, http.StatusOK, setup, err)
}

func (h *handler) resumeTemplateSetup(w http.ResponseWriter, r *http.Request) {
	setup, err := h.deps.TemplateSetups.Resume(r.Context(), r.PathValue("id"), r.PathValue("setup"))
	h.writeTemplateSetup(w, http.StatusAccepted, setup, err)
}

func (h *handler) abandonTemplateSetup(w http.ResponseWriter, r *http.Request) {
	setup, err := h.deps.TemplateSetups.Abandon(r.Context(), r.PathValue("id"), r.PathValue("setup"))
	h.writeTemplateSetup(w, http.StatusOK, setup, err)
}

func (h *handler) writeTemplateSetup(w http.ResponseWriter, status int, setup domain.TemplateSetup, err error) {
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, status, setup)
}
