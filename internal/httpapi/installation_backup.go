package httpapi

import (
	"mime"
	"net/http"
	"path/filepath"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

type InstallationBackupRequest struct {
	Destination domain.InstallationBackupTarget `json:"destination"`
}

type InstallationBackupScheduleRequest struct {
	Daily *bool `json:"daily"`
}

func (h *handler) installationBackupStatus(w http.ResponseWriter, r *http.Request) {
	status, err := h.deps.InstallationBackups.Status(r.Context())
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, status)
}

func (h *handler) createInstallationBackup(w http.ResponseWriter, r *http.Request) {
	var req InstallationBackupRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	backup, err := h.deps.InstallationBackups.Create(r.Context(), req.Destination)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusCreated, backup)
}

func (h *handler) setInstallationBackupSchedule(w http.ResponseWriter, r *http.Request) {
	var req InstallationBackupScheduleRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	if req.Daily == nil {
		h.writeError(w, domain.InvalidField("daily", "Choose whether to schedule daily Installation Backups."))
		return
	}
	if err := h.deps.InstallationBackups.SetDaily(r.Context(), *req.Daily); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) downloadInstallationBackup(w http.ResponseWriter, r *http.Request) {
	file, err := h.deps.InstallationBackups.Download(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	defer file.Close()
	name := filepath.Base(file.Name())
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	http.ServeContent(w, r, name, time.Time{}, file)
}

func (h *handler) deleteInstallationBackup(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.InstallationBackups.Delete(r.Context(), r.PathValue("id")); err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
