package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/service"
)

type RecoveryChecklistResponse struct {
	RecoveryMode bool                       `json:"recovery_mode"`
	Checklist    *service.RecoveryChecklist `json:"checklist,omitempty"`
}

func (h *handler) recoveryChecklist(w http.ResponseWriter, r *http.Request) {
	if h.deps.Recovery == nil {
		h.writeJSON(w, http.StatusOK, RecoveryChecklistResponse{})
		return
	}
	checklist, err := h.deps.Recovery.Checklist(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, RecoveryChecklistResponse{true, &checklist})
}

func (h *handler) reviewRecoveryDomain(w http.ResponseWriter, r *http.Request) {
	if h.deps.Recovery == nil {
		http.NotFound(w, r)
		return
	}
	review, err := h.deps.Recovery.ReviewDomain(r.Context(), r.PathValue("hostname"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, review)
}

func (h *handler) recoveryAction(w http.ResponseWriter, r *http.Request) {
	if h.deps.Recovery == nil {
		http.NotFound(w, r)
		return
	}
	var input service.RecoveryDecision
	if err := decodeJSON(w, r, &input); err != nil {
		h.writeError(w, err)
		return
	}
	if err := h.deps.Recovery.Decide(r.Context(), input); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) blockRecovery(w http.ResponseWriter, _ *http.Request) {
	h.writeError(w, service.ErrRecoveryConflict)
}

// Fail closed for new mutating routes. Deployment and Backup admission
// read their durable resource grants at the point of use.
func (h *handler) restrictRecoveryAPI(api *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern := api.Handler(r)
		switch pattern {
		case "POST /api/v1/recovery/actions", "POST /api/v1/recovery/nodes/{id}/reenroll",
			"POST /api/v1/apps/{id}/volume-restore/preview", "POST /api/v1/apps/{id}/volume-restore/preview/cancel",
			"POST /api/v1/apps/{id}/volume-restore", "POST /api/v1/apps/{id}/volume-restore/{setID}/rollback",
			"POST /api/v1/apps/{id}/volume-restore/{setID}/discard", "POST /api/v1/apps/{id}/volume-restore/{setID}/reconcile",
			"POST /api/v1/apps/{id}/volume-restore/{setID}/abandon",
			"POST /api/v1/cloudflare-connection/check", "PUT /api/v1/cloudflare-connection",
			"POST /api/v1/apps/{id}/deployments", "POST /api/v1/apps/{id}/deployments/{deploymentID}/cancel",
			"POST /api/v1/apps/{id}/deployments/{deploymentID}/redeploy", "POST /api/v1/apps/{id}/deployments/{deploymentID}/rollback",
			"POST /api/v1/databases/{id}/backups":
			api.ServeHTTP(w, r)
		case "GET /api/v1/databases/{id}/admin-tool":
			h.blockRecovery(w, r)
		default:
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				api.ServeHTTP(w, r)
			} else {
				h.blockRecovery(w, r)
			}
		}
	})
}
