package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
)

// CloudflareConnection is the body of every answer of
// /api/v1/cloudflare-connection: the Connection, null when there is
// none, and the hostnames of the Domains whose DNS record Pantalan keeps
// through it, which removing it leaves to the Admin. Its token is never
// in it.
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
	h.writeCloudflareConnection(w, c, ok, err)
}

func (h *handler) checkCloudflareToken(w http.ResponseWriter, r *http.Request) {
	var req CloudflareTokenRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	c, err := h.deps.Cloudflare.Check(r.Context(), req.Token)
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
	c, err := h.deps.Cloudflare.Save(r.Context(), req.Token)
	h.writeCloudflareConnection(w, c, true, err)
}

func (h *handler) removeCloudflareConnection(w http.ResponseWriter, r *http.Request) {
	h.writeCloudflareConnection(w, domain.CloudflareConnection{}, false, h.deps.Cloudflare.Remove(r.Context()))
}

func (h *handler) writeCloudflareConnection(w http.ResponseWriter, c domain.CloudflareConnection, ok bool, err error) {
	if err != nil {
		h.writeError(w, err)
		return
	}
	out := CloudflareConnection{Domains: h.deps.Cloudflare.Domains()}
	if ok {
		out.Connection = &c
	}
	h.writeJSON(w, http.StatusOK, out)
}
