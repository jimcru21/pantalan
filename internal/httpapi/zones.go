package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
)

// ZoneRecordRequest is the body of POST /api/v1/zones/{zone}/records and
// of PUT /api/v1/zones/{zone}/records/{id}: a DNS record of the Zone
// named zone, as domain.ZoneRecord says, of one of
// domain.EditableRecordTypes. A TTL left out is automatic. Each answers
// the record as Cloudflare holds it (a domain.ZoneRecord), and GET
// /api/v1/zones/{zone}/records answers every record of the Zone. A Zone
// the Cloudflare Connection doesn't see is a 404; Cloudflare unreachable
// is a 502.
type ZoneRecordRequest struct {
	Type     string `json:"type"`
	Name     string `json:"name"`
	Content  string `json:"content"`
	TTL      int    `json:"ttl"`
	Priority int    `json:"priority"`
	Proxied  bool   `json:"proxied"`
}

func (q ZoneRecordRequest) record() domain.ZoneRecord {
	return domain.ZoneRecord{Type: q.Type, Name: q.Name, Content: q.Content, TTL: q.TTL, Priority: q.Priority, Proxied: q.Proxied}
}

func (h *handler) zoneRecords(w http.ResponseWriter, r *http.Request) {
	records, err := h.deps.Cloudflare.ZoneRecords(r.Context(), r.PathValue("zone"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, records)
}

func (h *handler) createZoneRecord(w http.ResponseWriter, r *http.Request) {
	var req ZoneRecordRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	made, err := h.deps.Cloudflare.CreateZoneRecord(r.Context(), r.PathValue("zone"), req.record())
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusCreated, made)
}

func (h *handler) updateZoneRecord(w http.ResponseWriter, r *http.Request) {
	var req ZoneRecordRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	changed, err := h.deps.Cloudflare.UpdateZoneRecord(r.Context(), r.PathValue("zone"), r.PathValue("id"), req.record())
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, changed)
}

func (h *handler) deleteZoneRecord(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.Cloudflare.DeleteZoneRecord(r.Context(), r.PathValue("zone"), r.PathValue("id")); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
