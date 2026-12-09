package httpapi

import "net/http"

// AddDomainRequest is the body of POST /api/v1/apps/{id}/domains: the
// hostname to serve the App at, bare, in any case (it is stored
// lowercase), and, to redirect instead of serve, the serving Domain of
// the App to redirect to.
type AddDomainRequest struct {
	Hostname   string `json:"hostname"`
	RedirectTo string `json:"redirect_to,omitempty"`
}

// UpdateDomainRequest is the body of PATCH
// /api/v1/apps/{id}/domains/{hostname}. A field left out stays as it is.
type UpdateDomainRequest struct {
	// RedirectTo makes the Domain redirect to that serving Domain of the
	// App, or serve when it is "".
	RedirectTo *string `json:"redirect_to,omitempty"`
	// Enabled turns the Domain on, or off: the proxy stops answering for
	// it, but its hostname stays the App's.
	Enabled *bool `json:"enabled,omitempty"`
}

// addDomain adds a Domain to an App and answers the App. The live
// Deployment is served (or redirected) there at once.
func (h *handler) addDomain(w http.ResponseWriter, r *http.Request) {
	var req AddDomainRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	app, err := h.deps.Apps.AddDomain(r.Context(), r.PathValue("id"), req.Hostname, req.RedirectTo)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusCreated, appOf(app))
}

// updateDomain changes a Domain of an App and answers the App. The routes
// change at once.
func (h *handler) updateDomain(w http.ResponseWriter, r *http.Request) {
	var req UpdateDomainRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	app, err := h.deps.Apps.UpdateDomain(r.Context(), r.PathValue("id"), r.PathValue("hostname"), req.RedirectTo, req.Enabled)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, appOf(app))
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
