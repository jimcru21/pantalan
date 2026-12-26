package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// VolumeRestorePreviewRequest selects history or exact S3 coordinates, never both.
type VolumeRestorePreviewRequest struct {
	BackupID           string                        `json:"backup_id,omitempty"`
	Object             *domain.BackupObject          `json:"object,omitempty"`
	InstallationID     string                        `json:"installation_id"`
	SigningFingerprint string                        `json:"signing_fingerprint"`
	RecoveryKey        string                        `json:"recovery_key"`
	ReadCredentials    *VolumeRestoreReadCredentials `json:"read_credentials,omitempty"`
	ReplacementNodeID  string                        `json:"replacement_node_id,omitempty"`
	FencedSourceNodeID string                        `json:"fenced_source_node_id,omitempty"`
}

type VolumeRestoreReadCredentials struct {
	AccessKey    string `json:"access_key"`
	SecretKey    string `json:"secret_key"`
	SessionToken string `json:"session_token,omitempty"`
}

type VolumeRestoreConfirmation struct {
	Confirmation string `json:"confirmation"`
	AppName      string `json:"app_name"`
}

type VolumeSetConfirmation struct {
	Confirm      bool   `json:"confirm"`
	FencedNodeID string `json:"fenced_node_id,omitempty"`
}

type VolumeRestoreStatus struct {
	Set                      service.VolumeSetStatus `json:"set"`
	RetainedUsageUnavailable bool                    `json:"retained_usage_unavailable,omitempty"`
}

const restorePreviewLifetime = 15 * time.Minute

type restorePreparation struct {
	prepared              *service.PreparedVolumeRestore
	confirmation, appName string
	done                  chan struct{}
}

func (h *handler) getVolumeRestore(w http.ResponseWriter, r *http.Request) {
	s, err := h.deps.Deployer.VolumeSetStatus(r.Context(), r.PathValue("id"))
	if err != nil && s.Phase != service.VolumeSetRetained {
		h.writeError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, VolumeRestoreStatus{Set: s, RetainedUsageUnavailable: err != nil})
}

func (h *handler) prepareVolumeRestore(w http.ResponseWriter, r *http.Request) {
	if h.deps.VolumeRestore == nil {
		h.writeError(w, domain.ConflictingField("object", "Volume Restore is unavailable."))
		return
	}
	var input VolumeRestorePreviewRequest
	if decodeJSON(w, r, &input) != nil {
		h.writeError(w, domain.InvalidField("object", "Supply a valid Volume Restore preview request."))
		return
	}
	if (input.BackupID != "") == (input.Object != nil) {
		h.writeError(w, domain.InvalidField("object", "Choose a Volume Backup from history or supply exact S3 coordinates."))
		return
	}
	appID, ctx := r.PathValue("id"), r.Context()
	req := service.VolumeRestoreRequest{
		Trust:             domain.InstallationBackupTrust{InstallationID: input.InstallationID, SigningFingerprint: input.SigningFingerprint, RecoveryKey: input.RecoveryKey},
		ReplacementNodeID: input.ReplacementNodeID, FencedSourceNodeID: input.FencedSourceNodeID,
	}
	if creds := input.ReadCredentials; creds != nil {
		req.ReadCredentials = &service.VolumeRestoreCredentials{AccessKey: creds.AccessKey, SecretKey: creds.SecretKey, SessionToken: creds.SessionToken}
	}
	if input.Object != nil {
		req.Object = *input.Object
	} else {
		b, err := h.deps.Deployer.VolumeBackup(ctx, appID, input.BackupID)
		if err != nil {
			h.writeError(w, err)
			return
		}
		if b.Status != domain.VolumeBackupProtected {
			h.writeError(w, domain.ConflictingField("backup_id", "Choose a protected Volume Backup from history."))
			return
		}
		if b.Fingerprint == "" {
			h.writeError(w, domain.ConflictingField("backup_id", "This history entry has no verified artifact fingerprint. Use exact S3 coordinates and the original Recovery Kit."))
			return
		}
		req.Object, req.ExpectedFingerprint = b.Object, b.Fingerprint
	}
	p, err := h.deps.VolumeRestore.Prepare(ctx, appID, req)
	if err != nil {
		// Provider errors can contain credentials. Only pass known operator errors through.
		if ctx.Err() != nil {
			return
		}
		if !errors.Is(err, domain.ErrInvalid) && !errors.Is(err, domain.ErrConflict) && !errors.Is(err, domain.ErrNotFound) && !errors.Is(err, service.ErrNotConnected) {
			err = domain.InvalidField("object", "Could not prepare the Volume Restore. Check the exact S3 coordinates, read access and target App Node, then retry.")
		}
		h.writeError(w, err)
		return
	}
	preview := p.Preview()
	entry := &restorePreparation{prepared: p, confirmation: preview.Confirmation, appName: preview.Target.AppName, done: make(chan struct{})}
	h.restoreMu.Lock()
	old := h.restorePreviews[appID]
	h.restorePreviews[appID] = entry
	if old != nil {
		close(old.done)
	}
	h.restoreMu.Unlock()
	if old != nil {
		old.prepared.Close()
	}
	go func() {
		timer := time.NewTimer(restorePreviewLifetime)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-h.deps.Stopping:
		case <-entry.done:
			return
		}
		if pending, _ := h.takeVolumePreview(appID, entry.confirmation, nil); pending != nil {
			pending.Close()
		}
	}()
	h.writeJSON(w, http.StatusOK, preview)
}

// A confirmation can only consume its own App's current preparation.
func (h *handler) takeVolumePreview(appID, confirmation string, name *string) (*service.PreparedVolumeRestore, error) {
	h.restoreMu.Lock()
	defer h.restoreMu.Unlock()
	entry := h.restorePreviews[appID]
	if entry == nil || entry.confirmation != confirmation {
		return nil, domain.ConflictingField("confirmation", "This Volume Restore preview is no longer available. Prepare another preview.")
	}
	if name != nil && *name != entry.appName {
		return nil, domain.InvalidField("app_name", "Type the App name exactly as shown in the preview.")
	}
	delete(h.restorePreviews, appID)
	close(entry.done)
	return entry.prepared, nil
}

func (h *handler) cancelVolumeRestore(w http.ResponseWriter, r *http.Request) {
	var input VolumeRestoreConfirmation
	if err := decodeJSON(w, r, &input); err != nil {
		h.writeError(w, err)
		return
	}
	if p, _ := h.takeVolumePreview(r.PathValue("id"), input.Confirmation, nil); p != nil {
		p.Close()
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) applyVolumeRestore(w http.ResponseWriter, r *http.Request) {
	var input VolumeRestoreConfirmation
	if err := decodeJSON(w, r, &input); err != nil {
		h.writeError(w, err)
		return
	}
	if !h.allowVolumeRestoreChange(w, r) {
		return
	}
	p, err := h.takeVolumePreview(r.PathValue("id"), input.Confirmation, &input.AppName)
	if err == nil {
		defer p.Close()
		_, err = h.deps.Deployer.RestoreVolumes(r.Context(), p, input.Confirmation)
	}
	if err != nil {
		h.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) changeVolumeSet(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var input VolumeSetConfirmation
		if err := decodeJSON(w, r, &input); err != nil {
			h.writeError(w, err)
			return
		}
		if !input.Confirm {
			h.writeError(w, domain.InvalidField("confirm", "Confirm the Volume set operation."))
			return
		}
		if !h.allowVolumeRestoreChange(w, r) {
			return
		}
		ctx, app, set := r.Context(), r.PathValue("id"), r.PathValue("setID")
		var err error
		switch action {
		case "rollback":
			_, err = h.deps.Deployer.RollbackVolumes(ctx, app, set, input.Confirm)
		case "discard":
			err = h.deps.Deployer.DiscardRetainedVolumes(ctx, app, set, input.Confirm)
		case "reconcile":
			_, err = h.deps.Deployer.ReconcileVolumeRestore(ctx, app, set)
		case "abandon":
			err = h.deps.Deployer.AbandonVolumeRestore(ctx, app, set, input.FencedNodeID)
		}
		if err != nil {
			h.writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h *handler) allowVolumeRestoreChange(w http.ResponseWriter, r *http.Request) bool {
	if recovery := h.deps.Recovery; recovery != nil {
		if err := recovery.CheckVolumeRestore(r.Context()); err != nil {
			h.writeError(w, err)
			return false
		}
	}
	return true
}
