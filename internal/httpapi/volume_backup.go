package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

type VolumeBackupRequest struct {
	AllowDowntime bool `json:"allow_downtime"`
}

type DiscardVolumeBackupRequest struct {
	Confirm bool `json:"confirm"`
}

func (h *handler) listVolumeBackups(w http.ResponseWriter, r *http.Request) {
	backups, err := h.deps.Deployer.VolumeBackups(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, backups)
}

func (h *handler) getVolumeBackup(w http.ResponseWriter, r *http.Request) {
	b, err := h.deps.Deployer.VolumeBackup(r.Context(), r.PathValue("id"), r.PathValue("backupID"))
	h.writeVolumeBackup(w, http.StatusOK, b, err)
}

func (h *handler) startVolumeBackup(w http.ResponseWriter, r *http.Request) {
	var input VolumeBackupRequest
	if err := decodeJSON(w, r, &input); err != nil {
		h.writeError(w, err)
		return
	}
	b, err := h.deps.Deployer.StartVolumeBackup(r.Context(), r.PathValue("id"), service.VolumeBackupOptions{AllowDowntime: input.AllowDowntime})
	h.writeVolumeBackup(w, http.StatusAccepted, b, err)
}

func (h *handler) retryVolumeBackup(w http.ResponseWriter, r *http.Request) {
	b, err := h.deps.Deployer.RetryVolumeBackup(r.Context(), r.PathValue("id"), r.PathValue("backupID"))
	h.writeVolumeBackup(w, http.StatusAccepted, b, err)
}

func (h *handler) discardVolumeBackup(w http.ResponseWriter, r *http.Request) {
	var input DiscardVolumeBackupRequest
	if err := decodeJSON(w, r, &input); err != nil {
		h.writeError(w, err)
		return
	}
	if !input.Confirm {
		h.writeError(w, domain.InvalidField("confirm", "Confirm that this unprotected Volume Backup staging may be discarded."))
		return
	}
	b, err := h.deps.Deployer.DiscardVolumeBackup(r.Context(), r.PathValue("id"), r.PathValue("backupID"))
	h.writeVolumeBackup(w, http.StatusAccepted, b, err)
}

func (h *handler) removeVolumeBackup(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.Deployer.RemoveVolumeBackup(r.Context(), r.PathValue("id"), r.PathValue("backupID")); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) writeVolumeBackup(w http.ResponseWriter, status int, b domain.VolumeBackup, err error) {
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, status, b)
}
