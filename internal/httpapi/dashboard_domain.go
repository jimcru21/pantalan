package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// DashboardDomain is the body of every answer of
// /api/v1/dashboard-domain: the Dashboard Domain, "" when none is set,
// its Certificate, the Public IP its DNS must point at ("" while
// unknown), the Dashboard listener's port, where the Dashboard stays
// reachable at that address, and the GitHub Connections whose webhook
// URL is still on a hostname it had and has no longer.
type DashboardDomain struct {
	Hostname            string             `json:"hostname"`
	Certificate         domain.Certificate `json:"certificate" tstype:"domain.Certificate"`
	PublicIP            string             `json:"public_ip"`
	DashboardPort       string             `json:"dashboard_port"`
	StrandedConnections []GitHubConnection `json:"stranded_connections"`
}

// DashboardDomainRequest is the body of PUT /api/v1/dashboard-domain:
// the hostname, bare, in any case (it is stored lowercase).
type DashboardDomainRequest struct {
	Hostname string `json:"hostname"`
}

func (h *handler) dashboardDomain(w http.ResponseWriter, r *http.Request) {
	d, err := h.deps.DashboardDomain.Get(r.Context())
	h.writeDashboardDomain(w, d, err)
}

func (h *handler) setDashboardDomain(w http.ResponseWriter, r *http.Request) {
	var req DashboardDomainRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	d, err := h.deps.DashboardDomain.Set(r.Context(), req.Hostname)
	h.writeDashboardDomain(w, d, err)
}

func (h *handler) removeDashboardDomain(w http.ResponseWriter, r *http.Request) {
	d, err := h.deps.DashboardDomain.Remove(r.Context())
	h.writeDashboardDomain(w, d, err)
}

func (h *handler) retryDashboardCertificate(w http.ResponseWriter, r *http.Request) {
	d, err := h.deps.DashboardDomain.RetryCertificate(r.Context())
	h.writeDashboardDomain(w, d, err)
}

func (h *handler) writeDashboardDomain(w http.ResponseWriter, d service.DashboardDomain, err error) {
	if err != nil {
		h.writeError(w, err)
		return
	}
	out := DashboardDomain{Hostname: d.Hostname, Certificate: d.Certificate, DashboardPort: h.deps.DashboardPort, StrandedConnections: make([]GitHubConnection, len(d.Stranded))}
	if h.deps.PublicIP != nil {
		out.PublicIP = h.deps.PublicIP.IP()
	}
	for i, c := range d.Stranded {
		out.StrandedConnections[i] = connectionOf(c)
	}
	h.writeJSON(w, http.StatusOK, out)
}
