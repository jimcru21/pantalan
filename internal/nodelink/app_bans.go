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

const appBansPath = "/app-bans"

func (l *Link) SyncAppBans(ctx context.Context, change service.AppBanSync) (map[string]domain.AppBanReport, error) {
	body, err := json.Marshal(change)
	if err != nil {
		return nil, err
	}
	answer, err := l.call(ctx, http.MethodPost, appBansPath, nil, bytes.NewReader(body), http.StatusOK)
	var denied refusal
	if errors.As(err, &denied) && denied.status == http.StatusNotFound {
		return nil, service.ErrAppBanUpgrade
	}
	if err != nil {
		return nil, err
	}
	var reports map[string]domain.AppBanReport
	err = json.Unmarshal(answer, &reports)
	return reports, err
}

func (a *Agent) syncAppBans(w http.ResponseWriter, r *http.Request) {
	var change service.AppBanSync
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20)).Decode(&change); err != nil {
		http.Error(w, "invalid App ban policy", http.StatusBadRequest)
		return
	}
	a.dmu.Lock()
	defer a.dmu.Unlock()
	if r.Context().Err() != nil {
		return
	}
	reports, err := service.ApplyAppBanSync(a.Proxy, change, func(table []service.NodeDomain) { a.applyDomains(r, table) })
	if errors.Is(err, service.ErrAppBanUpgrade) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		a.Log.Warn("sync App bans", "err", err)
		http.Error(w, "App ban enforcement unconfirmed", http.StatusServiceUnavailable)
		return
	}
	if r.Context().Err() == nil {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(reports)
	}
}
