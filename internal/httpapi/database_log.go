package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// streamDatabaseLog streams a Database's Database Log as Server-Sent
// Events, as streamAppLog does an App Log: the last lines of its current
// container, then each line as it writes it. Each "message" event's id
// is the line's time in Unix nanoseconds, so a reconnect goes on after
// it. The stream ends with "done" (data: "stopped") once the Database is
// stopped or failed and everything its container wrote is sent.
func (h *handler) streamDatabaseLog(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var since time.Time
	if last := r.Header.Get("Last-Event-ID"); last != "" {
		n, err := strconv.ParseInt(last, 10, 64)
		if err != nil || n <= 0 {
			h.writeError(w, fmt.Errorf("%w: Last-Event-ID %q is not a place in the Database Log", domain.ErrInvalid, last))
			return
		}
		since = time.Unix(0, n).UTC()
	}
	if _, err := h.deps.Databases.Get(r.Context(), id); err != nil {
		h.writeError(w, err)
		return
	}

	ctx, cancel := h.streamContext(r)
	defer cancel()
	es, err := openEventStream(w)
	if err != nil {
		return // the client has gone
	}
	err = h.deps.Databases.FollowLog(ctx, id, since, func(l service.LogLine) error {
		text := cleanText([]byte(l.Text))
		if text == "" {
			return nil
		}
		return es.send(message, strconv.FormatInt(l.Time.UnixNano(), 10), text)
	})
	switch {
	case errors.Is(err, service.ErrDatabaseNotRunning), errors.Is(err, domain.ErrNotFound):
		_ = es.send(StreamDone, "", string(DatabaseLogStopped))
	case ctx.Err() != nil:
		// The client left, the session ended or the service is stopping.
	default:
		// The browser reconnects, from the last line it got.
		h.deps.Log.Warn("stream database log", "database", id, "err", err)
	}
}
