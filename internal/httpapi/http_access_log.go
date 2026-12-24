package httpapi

import (
	"errors"
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

type HTTPAccessLog struct {
	NodeName   string                   `json:"node_name"`
	Available  bool                     `json:"available"`
	Enabled    bool                     `json:"enabled"`
	Generation string                   `json:"generation,omitempty"`
	Entries    []domain.HTTPAccessEntry `json:"entries" tstype:"domain.HTTPAccessEntry[]"`
}

func (h *handler) getHTTPAccessLog(w http.ResponseWriter, r *http.Request) {
	id, available, enabled, snapshot, err := h.deps.Serving.HTTPAccessLog(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	node, err := h.deps.Nodes.Get(r.Context(), id)
	if err != nil {
		h.writeError(w, err)
		return
	}
	entries := snapshot.Entries
	if entries == nil {
		entries = []domain.HTTPAccessEntry{}
	}
	h.writeJSON(w, http.StatusOK, HTTPAccessLog{
		NodeName: node.Name, Available: available, Enabled: enabled, Generation: snapshot.Generation, Entries: entries,
	})
}

func (h *handler) putHTTPAccessLog(w http.ResponseWriter, r *http.Request) {
	var change struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decodeJSON(w, r, &change); err != nil {
		h.writeError(w, err)
		return
	}
	if change.Enabled == nil {
		h.writeError(w, domain.InvalidField("enabled", "enabled is required"))
		return
	}
	if err := h.deps.Serving.SetHTTPAccessCapture(r.Context(), r.PathValue("id"), *change.Enabled); err != nil {
		if errors.Is(err, service.ErrHTTPAccessLogUnavailable) {
			h.writeJSON(w, http.StatusServiceUnavailable, ErrorResponse{Error: err.Error()})
		} else {
			h.writeError(w, err)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
