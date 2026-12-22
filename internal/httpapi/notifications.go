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

// unseenNotifications answers how many Notifications are unseen, for the
// Dashboard's bell.
func (h *handler) unseenNotifications(w http.ResponseWriter, r *http.Request) {
	n, err := h.deps.Notifications.Unseen(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, UnseenNotifications{Count: n})
}

// streamNotifications sends a NotificationsChanged event, as a
// Server-Sent Event, each time the Notifications change. It sends nothing
// on connect and has no ids: the browser reads them again on every
// (re)connect.
func (h *handler) streamNotifications(w http.ResponseWriter, r *http.Request) {
	changed, stop := h.deps.Notifications.Changes()
	defer stop()
	ctx, cancel := h.streamContext(r)
	defer cancel()
	es, err := openEventStream(w)
	if err != nil {
		return // the client has gone
	}
	for {
		select {
		case <-ctx.Done():
			return // the client left, the session ended or the service is stopping
		case <-changed:
			if es.send(NotificationsChanged, "", "") != nil {
				return
			}
		}
	}
}

// SeenNotifications is the body of POST /api/v1/notifications/seen: the
// ids of the Notifications the Admin was shown, which are marked seen.
type SeenNotifications struct {
	IDs []string `json:"ids"`
}

// markNotificationsSeen marks the Notifications the Admin was shown seen.
func (h *handler) markNotificationsSeen(w http.ResponseWriter, r *http.Request) {
	var req SeenNotifications
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	if err := h.deps.Notifications.MarkSeen(r.Context(), req.IDs); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ClearNotifications is the body of POST /api/v1/notifications/clear:
// the ids of the Notifications to remove from the Dashboard.
type ClearNotifications struct {
	IDs []string `json:"ids"`
}

func (h *handler) clearNotifications(w http.ResponseWriter, r *http.Request) {
	var req ClearNotifications
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	if err := h.deps.Notifications.Clear(r.Context(), req.IDs); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// NotificationWebhook is the body of GET and PUT
// /api/v1/notifications/webhook: the Notification Webhook's host, "" when
// none is set. Its URL is never answered: it carries a token.
type NotificationWebhook struct {
	Host string `json:"host"`
}

// NotificationWebhookURL is the body of PUT /api/v1/notifications/webhook:
// an absolute http or https URL, or "" to turn the webhook off.
type NotificationWebhookURL struct {
	URL string `json:"url"`
}

func (h *handler) notificationWebhook(w http.ResponseWriter, r *http.Request) {
	host, err := h.deps.Notifications.Webhook(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, NotificationWebhook{Host: host})
}

func (h *handler) setNotificationWebhook(w http.ResponseWriter, r *http.Request) {
	var req NotificationWebhookURL
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	host, err := h.deps.Notifications.SetWebhook(r.Context(), req.URL)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, NotificationWebhook{Host: host})
}

// testNotificationWebhook sends a test message and answers no content, or
// a 502 saying why it failed.
func (h *handler) testNotificationWebhook(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.Notifications.TestWebhook(r.Context()); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
