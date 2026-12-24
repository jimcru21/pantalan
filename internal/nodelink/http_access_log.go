package nodelink

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/pantalan/pantalan/internal/service"
)

const httpAccessPath = "/http-access-log"

func (l *Link) ReadHTTPAccessLog(ctx context.Context, app, session string) (service.HTTPAccessLogSnapshot, error) {
	query := url.Values{"app": {app}, "session": {session}}
	answer, err := l.call(ctx, http.MethodGet, httpAccessPath, query, nil, http.StatusOK)
	var snapshot service.HTTPAccessLogSnapshot
	if err != nil {
		return snapshot, httpAccessError(err)
	}
	err = json.Unmarshal(answer, &snapshot)
	return snapshot, err
}

type httpAccessPolicy struct {
	Revision uint64
	Sessions map[string]string
}

func (l *Link) SyncHTTPAccessApps(ctx context.Context, sessions map[string]string) error {
	body, err := json.Marshal(httpAccessPolicy{l.httpAccessRevision.Add(1), sessions})
	if err != nil {
		return err
	}
	_, err = l.call(ctx, http.MethodPut, httpAccessPath, nil, bytes.NewReader(body), http.StatusNoContent)
	return httpAccessError(err)
}

func httpAccessError(err error) error {
	var denied refusal
	if errors.As(err, &denied) && denied.status == http.StatusNotFound {
		return service.ErrHTTPAccessLogUnavailable
	}
	return err
}

func (a *Agent) readHTTPAccessLog(w http.ResponseWriter, r *http.Request) {
	logs, ok := a.Proxy.(service.HTTPAccessLogs)
	if !ok {
		http.NotFound(w, r)
		return
	}
	query := r.URL.Query()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(logs.ReadHTTPAccessLog(query.Get("app"), query.Get("session")))
}

func (a *Agent) httpAccessSync() http.HandlerFunc {
	a.accessMu.Lock()
	a.accessConnection++
	connection := a.accessConnection
	a.accessMu.Unlock()
	var revision uint64
	return func(w http.ResponseWriter, r *http.Request) {
		logs, ok := a.Proxy.(service.HTTPAccessLogs)
		if !ok {
			http.NotFound(w, r)
			return
		}
		var policy httpAccessPolicy
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, callLimit)).Decode(&policy); err != nil {
			http.Error(w, "invalid HTTP Access Log policy", http.StatusBadRequest)
			return
		}
		a.accessMu.Lock()
		defer a.accessMu.Unlock()
		if r.Context().Err() != nil {
			return
		}
		// A stream can outlive its timeout, even across a lost connection.
		if connection != a.accessConnection || policy.Revision <= revision {
			http.Error(w, "superseded HTTP Access Log policy", http.StatusConflict)
			return
		}
		logs.SetHTTPAccessApps(policy.Sessions)
		revision = policy.Revision
		w.WriteHeader(http.StatusNoContent)
	}
}
