package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// CloudflareConnection is the body of every answer of
// /api/v1/cloudflare-connection: the Connection, null when there is
// none, and the hostnames of the Domains that depend on it: those whose
// DNS record Pantalan keeps through it, which removing it leaves to the
// Admin, and those on Cloudflare Origin CA, whose renewal needs it. Its
// token is never in it.
type CloudflareConnection struct {
	Connection *domain.CloudflareConnection `json:"connection" tstype:"domain.CloudflareConnection | null,required"`
	Domains    []string                     `json:"domains"`
}

// CloudflareTokenRequest is the body of PUT /api/v1/cloudflare-connection
// and of POST /api/v1/cloudflare-connection/check: a Cloudflare API
// token. POST .../check answers what Cloudflare says the token can do
// (a domain.CloudflareConnection), and saves nothing.
type CloudflareTokenRequest struct {
	Token string `json:"token"`
}

func (h *handler) cloudflareConnection(w http.ResponseWriter, r *http.Request) {
	c, ok, err := h.deps.Cloudflare.Get(r.Context())
	h.writeCloudflareConnection(w, r, c, ok, err)
}

func (h *handler) checkCloudflareToken(w http.ResponseWriter, r *http.Request) {
	var req CloudflareTokenRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	c, err := h.cloudflareToken(r, req.Token, false)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, c)
}

func (h *handler) saveCloudflareConnection(w http.ResponseWriter, r *http.Request) {
	var req CloudflareTokenRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	c, err := h.cloudflareToken(r, req.Token, true)
	h.writeCloudflareConnection(w, r, c, true, err)
}

func (h *handler) cloudflareToken(r *http.Request, token string, save bool) (domain.CloudflareConnection, error) {
	ctx := r.Context()
	cf := h.deps.Cloudflare
	apply := cf.Check
	if save {
		apply = cf.Save
	}
	if h.deps.Recovery == nil {
		return apply(ctx, token)
	}
	var c domain.CloudflareConnection
	err := h.deps.Recovery.AfterActivation(ctx, func() error {
		_, exists, err := cf.Get(ctx)
		if err != nil {
			return err
		}
		if !exists {
			return service.ErrRecoveryConflict
		}
		// DNSService.KeepAll is suspended until recovery has completed.
		c, err = apply(ctx, token)
		return err
	})
	return c, err
}

func (h *handler) refreshCloudflareConnection(w http.ResponseWriter, r *http.Request) {
	c, err := h.deps.Cloudflare.Refresh(r.Context())
	h.writeCloudflareConnection(w, r, c, true, err)
}

func (h *handler) removeCloudflareConnection(w http.ResponseWriter, r *http.Request) {
	h.writeCloudflareConnection(w, r, domain.CloudflareConnection{}, false, h.deps.Cloudflare.Remove(r.Context()))
}

func (h *handler) writeCloudflareConnection(w http.ResponseWriter, r *http.Request, c domain.CloudflareConnection, ok bool, err error) {
	var dependents []string
	if err == nil {
		dependents, err = h.deps.Cloudflare.Dependents(r.Context())
	}
	if err != nil {
		h.writeError(w, err)
		return
	}
	out := CloudflareConnection{Domains: dependents}
	if ok {
		out.Connection = &c
	}
	h.writeJSON(w, http.StatusOK, out)
}
