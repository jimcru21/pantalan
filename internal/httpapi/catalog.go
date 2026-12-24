package httpapi

import (
	"errors"
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
)

// Catalog is the installation's accepted release and its read-only Template content.
type Catalog struct {
	Repository string                   `json:"repository"`
	Tag        string                   `json:"tag"`
	SHA256     string                   `json:"sha256"`
	Templates  []domain.CatalogTemplate `json:"templates"`
}

func (h *handler) readCatalog(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	snapshot, err := h.deps.Catalog.Read(r.Context())
	if errors.Is(err, domain.ErrNotFound) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeCatalog(w, snapshot)
}

func (h *handler) refreshCatalog(w http.ResponseWriter, r *http.Request) {
	snapshot, err := h.deps.Catalog.Refresh(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeCatalog(w, snapshot)
}

func (h *handler) writeCatalog(w http.ResponseWriter, snapshot domain.CatalogSnapshot) {
	templates, err := domain.CatalogTemplates(snapshot.Bytes)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, Catalog{Repository: snapshot.Repository, Tag: snapshot.Tag, SHA256: snapshot.SHA256, Templates: templates})
}
