package httpapi

import "net/http"

// AddDomainRequest is the body of POST /api/v1/apps/{id}/domains: the
// hostname to serve the App at, bare, in any case (it is stored
// lowercase).
type AddDomainRequest struct {
	Hostname string `json:"hostname"`
}

// addDomain adds a Domain to an App and answers the App. The live
// Deployment is served there at once.
func (h *handler) addDomain(w http.ResponseWriter, r *http.Request) {
	var req AddDomainRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	app, err := h.deps.Apps.AddDomain(r.Context(), r.PathValue("id"), req.Hostname)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusCreated, appOf(app))
}

// removeDomain removes a Domain from an App and answers the App. The
// hostname stops serving at once.
func (h *handler) removeDomain(w http.ResponseWriter, r *http.Request) {
	app, err := h.deps.Apps.RemoveDomain(r.Context(), r.PathValue("id"), r.PathValue("hostname"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, appOf(app))
}
