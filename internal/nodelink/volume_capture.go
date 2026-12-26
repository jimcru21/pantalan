package nodelink

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/pantalan/pantalan/internal/service"
)

const volumeCapturePath = "/volume-capture"

// VolumeCapture sends only the operation and its public recipient. Even the
// capture's response is metadata: staged ciphertext stays on the App Node.
func (l *Link) VolumeCapture(ctx context.Context, req service.VolumeCaptureRequest) (reply service.VolumeCaptureReply, err error) {
	body, err := json.Marshal(req)
	if err != nil {
		return reply, err
	}
	out, err := l.call(ctx, http.MethodPost, volumeCapturePath, nil, bytes.NewReader(body), http.StatusOK)
	if err == nil {
		err = json.Unmarshal(out, &reply)
	}
	return reply, err
}

func (a *Agent) volumeCapture(w http.ResponseWriter, r *http.Request) {
	if a.VolumeCapturer == nil {
		http.Error(w, "this Node does not support App Volume capture", http.StatusNotImplemented)
		return
	}
	var req service.VolumeCaptureRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "invalid Volume capture request", http.StatusBadRequest)
		return
	}
	reply, err := a.VolumeCapturer.VolumeCapture(r.Context(), req)
	if err != nil {
		a.Log.Warn("App Volume capture", "app", req.AppID, "err", err)
		http.Error(w, "the App Node could not complete the Volume capture step", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(reply)
}

// OpenVolumeCapture streams ciphertext over the authenticated link without
// materializing the response or applying the metadata RPC's size limit.
func (l *Link) OpenVolumeCapture(ctx context.Context, app, id string) (io.ReadCloser, error) {
	q := url.Values{"app": {app}, "id": {id}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://node-agent"+volumeCapturePath+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := l.cc.RoundTrip(req)
	if err != nil {
		return nil, fmt.Errorf("read staged Volume Backup: %w (%w)", err, service.ErrNotConnected)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("the App Node refused to open staged Volume Backup ciphertext: HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}

func (l *Link) DiscardVolumeCapture(ctx context.Context, app, id string) error {
	_, err := l.call(ctx, http.MethodDelete, volumeCapturePath, url.Values{"app": {app}, "id": {id}}, nil, http.StatusNoContent)
	return err
}

func (a *Agent) volumeCaptureArtifact(w http.ResponseWriter, r *http.Request) {
	artifacts, ok := a.VolumeCapturer.(service.VolumeCaptureArtifacts)
	if !ok {
		http.Error(w, "this Node does not support staged Volume Backups", http.StatusNotImplemented)
		return
	}
	app, id := r.URL.Query().Get("app"), r.URL.Query().Get("id")
	if r.Method == http.MethodDelete {
		if err := artifacts.DiscardVolumeCapture(r.Context(), app, id); err != nil {
			a.Log.Warn("discard staged Volume Backup", "app", app, "err", err)
			http.Error(w, "the App Node could not remove encrypted staging", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	source, err := artifacts.OpenVolumeCapture(r.Context(), app, id)
	if err != nil {
		a.Log.Warn("open staged Volume Backup", "app", app, "err", err)
		http.Error(w, "the App Node could not open encrypted staging", http.StatusServiceUnavailable)
		return
	}
	defer source.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	if _, err := io.Copy(w, source); err != nil {
		panic(http.ErrAbortHandler) // A failed read must not look like a complete stream.
	}
}
