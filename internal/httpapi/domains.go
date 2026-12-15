package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
)

// AddDomainRequest is the body of POST /api/v1/apps/{id}/domains: the
// hostname to serve the App at, bare, in any case (it is stored
// lowercase), and, to redirect instead of serve, the serving Domain of
// the App to redirect to. With no Certificate authority, the Domain
// gets Let's Encrypt.
type AddDomainRequest struct {
	Hostname             string                      `json:"hostname"`
	RedirectTo           string                      `json:"redirect_to,omitempty"`
	CertificateAuthority domain.CertificateAuthority `json:"certificate_authority,omitempty" tstype:"domain.CertificateAuthority"`
	// ReplaceDNSRecord answers a conflict: the hostname's records Pantalan
	// would replace with its A record. Left out, a conflict refuses the
	// Domain with a 409 on field "replace_dns_record" saying what they
	// point at; true replaces them, false leaves the record to the Admin.
	ReplaceDNSRecord *bool `json:"replace_dns_record,omitempty"`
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
	// CertificateAuthority is where the Domain's Certificate comes from.
	CertificateAuthority *domain.CertificateAuthority `json:"certificate_authority,omitempty" tstype:"domain.CertificateAuthority"`
}

// addDomain adds a Domain to an App and answers the App. The live
// Deployment is served (or redirected) there at once.
func (h *handler) addDomain(w http.ResponseWriter, r *http.Request) {
	var req AddDomainRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	app, err := h.deps.Apps.AddDomain(r.Context(), r.PathValue("id"), req.Hostname, req.RedirectTo, req.CertificateAuthority, req.ReplaceDNSRecord)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeApp(w, r, http.StatusCreated, app)
}

// updateDomain changes a Domain of an App and answers the App. The routes
// change at once.
func (h *handler) updateDomain(w http.ResponseWriter, r *http.Request) {
	var req UpdateDomainRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	app, err := h.deps.Apps.UpdateDomain(r.Context(), r.PathValue("id"), r.PathValue("hostname"), req.RedirectTo, req.Enabled, req.CertificateAuthority)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeApp(w, r, http.StatusOK, app)
}

// retryCertificate requests a Domain's failed Certificate again at once
// and answers the App. It is refused for a Domain that's off or on none.
func (h *handler) retryCertificate(w http.ResponseWriter, r *http.Request) {
	app, err := h.deps.Apps.RetryCertificate(r.Context(), r.PathValue("id"), r.PathValue("hostname"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeApp(w, r, http.StatusOK, app)
}

// replaceDNSRecord replaces a Domain's DNS records in conflict with the
// A record Pantalan keeps, and answers the App.
func (h *handler) replaceDNSRecord(w http.ResponseWriter, r *http.Request) {
	app, err := h.deps.Apps.ReplaceDNSRecord(r.Context(), r.PathValue("id"), r.PathValue("hostname"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeApp(w, r, http.StatusOK, app)
}

// removeDomain removes a Domain from an App and answers the App. The
// hostname stops serving at once.
func (h *handler) removeDomain(w http.ResponseWriter, r *http.Request) {
	app, err := h.deps.Apps.RemoveDomain(r.Context(), r.PathValue("id"), r.PathValue("hostname"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeApp(w, r, http.StatusOK, app)
}
