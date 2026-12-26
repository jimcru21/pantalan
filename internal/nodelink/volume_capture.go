package nodelink

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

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
