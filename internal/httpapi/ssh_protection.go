package httpapi

import (
	"fmt"
	"net/http"
	"net/netip"

	"github.com/pantalan/pantalan/internal/domain"
)

func (h *handler) nodeSSHProtection(action domain.SSHProtectionAction) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// requireCredential already verified a same-origin session when there is no Authorization header.
		if action != domain.SSHProtectionRead && r.Header.Get("Authorization") != "" {
			unauthorized(w)
			return
		}
		var ip netip.Addr
		if action == domain.SSHProtectionUnban {
			var err error
			ip, err = netip.ParseAddr(r.PathValue("ip"))
			if err != nil || ip.Zone() != "" {
				h.writeError(w, fmt.Errorf("%w: an IPv4 or IPv6 address is required", domain.ErrInvalid))
				return
			}
		}
		status, err := h.deps.Security.SSHProtection(r.Context(), r.PathValue("id"), action, ip)
		if err != nil {
			h.writeError(w, err)
			return
		}
		if action == domain.SSHProtectionEnable || action == domain.SSHProtectionDisable {
			h.deps.SSHBans.Wake()
		}
		h.writeJSON(w, http.StatusOK, status)
	}
}
