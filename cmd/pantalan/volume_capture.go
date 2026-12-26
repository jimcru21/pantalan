package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/pantalan/pantalan/internal/runtime/docker"
	"github.com/pantalan/pantalan/internal/service"
)

// volumeCaptureCmd answers one request on the owner-only systemd socket.
// Its state directory must remain root-owned; the caller sets no paths.
func volumeCaptureCmd(ctx context.Context, inv invocation) int {
	if len(inv.args) != 0 || os.Geteuid() != 0 {
		return 2
	}
	var req service.VolumeCaptureRequest
	dec := json.NewDecoder(io.LimitReader(inv.stdio.In, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		fmt.Fprintln(inv.stdio.Err, "invalid Volume capture request:", err)
		return 1
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// The client keeps its write half open while waiting. EOF means it left.
	go func() {
		var b [1]byte
		_, _ = inv.stdio.In.Read(b[:])
		cancel()
	}()
	capture := docker.NewVolumeCapturer(docker.On(inv.world.DockerSocket), docker.VolumeCaptureStateDir)
	var err error
	switch req.Action {
	case service.VolumeCaptureRead:
		var source io.ReadCloser
		if source, err = capture.OpenVolumeCapture(ctx, req.AppID, req.ID); err == nil {
			defer source.Close()
			// A single ready byte precedes ciphertext; no whole-file buffering.
			if _, err = inv.stdio.Out.Write([]byte{1}); err == nil {
				_, err = io.Copy(inv.stdio.Out, source)
			}
		}
	case service.VolumeCaptureDiscard:
		if err = capture.DiscardVolumeCapture(ctx, req.AppID, req.ID); err == nil {
			err = json.NewEncoder(inv.stdio.Out).Encode(service.VolumeCaptureReply{})
		}
	default:
		var reply service.VolumeCaptureReply
		if reply, err = capture.VolumeCapture(ctx, req); err == nil {
			err = json.NewEncoder(inv.stdio.Out).Encode(reply)
		}
	}
	if err != nil {
		fmt.Fprintln(inv.stdio.Err, "Volume capture:", err)
		return 1
	}
	return 0
}
