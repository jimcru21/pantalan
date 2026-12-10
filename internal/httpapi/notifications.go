package httpapi

import "net/http"

// UnseenNotifications is the body of GET /api/v1/notifications/unseen:
// how many Notifications the Admin hasn't seen.
type UnseenNotifications struct {
	Count int `json:"count"`
}

// listNotifications answers the Notifications, newest first.
func (h *handler) listNotifications(w http.ResponseWriter, r *http.Request) {
	ns, err := h.deps.Notifications.List(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, ns)
}

// unseenNotifications answers how many Notifications are unseen; the
// Dashboard's sidebar polls it.
func (h *handler) unseenNotifications(w http.ResponseWriter, r *http.Request) {
	n, err := h.deps.Notifications.Unseen(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, UnseenNotifications{Count: n})
}

// markNotificationsSeen marks every Notification seen.
func (h *handler) markNotificationsSeen(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.Notifications.MarkAllSeen(r.Context()); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
