package httpapi

import (
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
)

// BackupDestinationSettings is the current destination, without credentials.
type BackupDestinationSettings struct {
	Destination *domain.BackupDestination `json:"destination" tstype:"domain.BackupDestination | null,required"`
}

// BackupDestinationRequest replaces the destination and its credentials.
type BackupDestinationRequest struct {
	Provider  domain.BackupProvider `json:"provider"`
	Endpoint  string                `json:"endpoint"`
	Bucket    string                `json:"bucket"`
	Region    string                `json:"region"`
	AccessKey string                `json:"access_key"`
	SecretKey string                `json:"secret_key"`
}

// BackupReadCredentials authorize reading an S3 Backup object.
type BackupReadCredentials struct {
	AccessKey    string `json:"access_key"`
	SecretKey    string `json:"secret_key"`
	SessionToken string `json:"session_token,omitempty"`
}

func (h *handler) backupDestination(w http.ResponseWriter, r *http.Request) {
	d, err := h.deps.Databases.BackupDestination(r.Context())
	h.writeBackupDestination(w, d, err)
}

func (h *handler) saveBackupDestination(w http.ResponseWriter, r *http.Request) {
	var req BackupDestinationRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, err)
		return
	}
	d, err := h.deps.Databases.SaveBackupDestination(r.Context(), domain.BackupDestinationConfig{
		Destination: domain.BackupDestination{Provider: req.Provider, Endpoint: req.Endpoint, Bucket: req.Bucket, Region: req.Region},
		AccessKey:   req.AccessKey, SecretKey: req.SecretKey,
	})
	h.writeBackupDestination(w, d, err)
}

func (h *handler) removeBackupDestination(w http.ResponseWriter, r *http.Request) {
	h.writeBackupDestination(w, nil, h.deps.Databases.DeleteBackupDestination(r.Context()))
}

func (h *handler) writeBackupDestination(w http.ResponseWriter, d *domain.BackupDestination, err error) {
	if err != nil {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, BackupDestinationSettings{Destination: d})
}
