package nodelink

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/pantalan/pantalan/internal/service"
)

const volumeSetPath = "/volume-set"

// VolumeSet sends JSON identities, then only for Stage a compressed plaintext
// stream over the authenticated link. A successful response is not enough:
// the sender must also have verified and finished writing the stream.
func (l *Link) VolumeSet(ctx context.Context, req service.VolumeSetRequest, archive service.VolumeRestoreArchive) (reply service.VolumeSetReply, err error) {
	header, err := json.Marshal(req)
	if err != nil {
		return reply, err
	}
	var body io.Reader = bytes.NewReader(header)
	var written <-chan error
	var pipe *io.PipeReader
	if archive != nil {
		r, w := io.Pipe()
		pipe = r
		done := make(chan error, 1)
		written = done
		body = r
		go func() {
			_, err := w.Write(header)
			if err == nil {
				err = archive.WriteArchive(ctx, w)
			}
			_ = w.CloseWithError(err)
			done <- err
		}()
	}
	out, err := l.call(ctx, http.MethodPost, volumeSetPath, nil, body, http.StatusOK)
	var sendErr error
	if pipe != nil {
		_ = pipe.Close()
		sendErr = <-written
	}
	if err != nil {
		return reply, err
	}
	if err = json.Unmarshal(out, &reply); err != nil {
		return reply, err
	}
	if reply.Problem == "" {
		err = sendErr
	}
	return reply, err
}

// DecodeVolumeSetRequest splits the bounded JSON header from an optional
// unbounded archive without losing any already buffered archive bytes.
func DecodeVolumeSetRequest(r io.Reader) (req service.VolumeSetRequest, remainder io.Reader, err error) {
	dec := json.NewDecoder(io.LimitReader(r, 1<<20))
	dec.DisallowUnknownFields()
	err = dec.Decode(&req)
	return req, io.MultiReader(dec.Buffered(), r), err
}

func (a *Agent) volumeSet(w http.ResponseWriter, r *http.Request) {
	if a.VolumeSets == nil {
		http.Error(w, "this Node does not support App Volume Restore", http.StatusNotImplemented)
		return
	}
	req, body, err := DecodeVolumeSetRequest(r.Body)
	if err != nil {
		http.Error(w, "invalid Volume Restore request", http.StatusBadRequest)
		return
	}
	reply, err := a.VolumeSets(r.Context(), req, body)
	if err != nil {
		a.Log.Warn("App Volume Restore", "app", req.AppID, "err", err)
		http.Error(w, "the App Node could not complete the Volume Restore step", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(reply)
}
