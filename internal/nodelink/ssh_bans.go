package nodelink

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

const sshBansPath = "/ssh-bans"

func (l *Link) SyncSSHBans(ctx context.Context, policy domain.SSHBanPolicy) (domain.SSHBanReport, error) {
	var report domain.SSHBanReport
	body, err := json.Marshal(policy)
	if err != nil {
		return report, err
	}
	answer, err := l.call(ctx, http.MethodPost, sshBansPath, nil, bytes.NewReader(body), http.StatusOK)
	var denied refusal
	if errors.As(err, &denied) && denied.status == http.StatusNotFound {
		return report, service.ErrSSHBanUpgrade
	}
	if err != nil {
		return report, err
	}
	err = json.Unmarshal(answer, &report)
	return report, err
}

func (a *Agent) syncSSHBans(w http.ResponseWriter, r *http.Request) {
	node, ok := a.SSHProtection.(service.SSHBanNode)
	if !ok {
		http.NotFound(w, r)
		return
	}
	var policy domain.SSHBanPolicy
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, callLimit)).Decode(&policy); err != nil {
		http.Error(w, "invalid SSH ban policy", http.StatusBadRequest)
		return
	}
	report, err := node.SyncSSHBans(r.Context(), policy)
	if err != nil {
		if r.Context().Err() == nil {
			a.Log.Warn("sync SSH bans", "err", err)
		}
		http.Error(w, "SSH ban state unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(report)
}
