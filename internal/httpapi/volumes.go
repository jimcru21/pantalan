package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
)

// AddVolumeRequest is the body of POST /api/v1/apps/{id}/volumes: the
// path in the App's container whose files are kept.
type AddVolumeRequest struct {
	Path string `json:"path"`
}

// UpdateVolumeRequest is the body of PATCH
// /api/v1/apps/{id}/volumes/{volumeID}. A field left out stays as it is.
type UpdateVolumeRequest struct {
	// Path moves the Volume, its files with it, on the next Deployment.
	Path *string `json:"path,omitempty"`
	// Removed false undoes a removal before the next Deployment deletes
	// the files; true removes the Volume, as DELETE does.
	Removed *bool `json:"removed,omitempty"`
}

// AppVolume is one Volume in GET /api/v1/apps/{id}/volumes, with how many
// bytes its files take.
type AppVolume struct {
	domain.Volume `tstype:",extends"`
	StorageUsed   int64 `json:"storage_used"`
}

// listVolumes answers an App's Volumes with the storage each uses.
func (h *handler) listVolumes(w http.ResponseWriter, r *http.Request) {
	usage, err := h.deps.Deployer.Volumes(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	out := make([]AppVolume, 0, len(usage))
	for _, u := range usage {
		out = append(out, AppVolume{Volume: u.Volume, StorageUsed: u.StorageUsed})
	}
	h.writeJSON(w, http.StatusOK, out)
}

// addVolume adds a Volume to an App and answers the App. The next
// Deployment mounts it.
func (h *handler) addVolume(w http.ResponseWriter, r *http.Request) {
	var req AddVolumeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	app, err := h.deps.Apps.AddVolume(r.Context(), r.PathValue("id"), req.Path)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusCreated, appOf(app))
}

// updateVolume changes a Volume of an App and answers the App.
func (h *handler) updateVolume(w http.ResponseWriter, r *http.Request) {
	var req UpdateVolumeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	app, err := h.deps.Apps.UpdateVolume(r.Context(), r.PathValue("id"), r.PathValue("volumeID"), req.Path, req.Removed)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, appOf(app))
}

// removeVolume removes a Volume of an App and answers the App. Its files
// are deleted once the next Deployment is live.
func (h *handler) removeVolume(w http.ResponseWriter, r *http.Request) {
	app, err := h.deps.Apps.RemoveVolume(r.Context(), r.PathValue("id"), r.PathValue("volumeID"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, appOf(app))
}
