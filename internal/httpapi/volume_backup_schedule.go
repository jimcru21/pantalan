package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
)

// VolumeBackupScheduleRequest replaces the App's daily UTC schedule. Enabling also consents to downtime.
type VolumeBackupScheduleRequest struct {
	Enabled               *bool  `json:"enabled"`
	TimeUTC               string `json:"time_utc,omitempty"`
	CaptureTimeoutMinutes int    `json:"capture_timeout_minutes,omitempty"`
	AllowDowntime         bool   `json:"allow_downtime,omitempty"`
}

func (h *handler) getVolumeBackupSchedule(w http.ResponseWriter, r *http.Request) {
	schedule, err := h.deps.Deployer.VolumeBackupSchedule(r.Context(), r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, schedule)
}

func (h *handler) setVolumeBackupSchedule(w http.ResponseWriter, r *http.Request) {
	var req VolumeBackupScheduleRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	if req.Enabled == nil {
		h.writeError(w, domain.InvalidField("enabled", "Choose whether to schedule daily Volume Backups."))
		return
	}
	cfg := domain.VolumeBackupScheduleConfig{Enabled: *req.Enabled, TimeUTC: req.TimeUTC, CaptureTimeoutMinutes: req.CaptureTimeoutMinutes}
	schedule, err := h.deps.Deployer.SetVolumeBackupSchedule(r.Context(), r.PathValue("id"), cfg, req.AllowDowntime)
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, schedule)
}
