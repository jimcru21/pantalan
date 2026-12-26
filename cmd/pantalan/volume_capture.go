package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/pantalan/pantalan/internal/nodelink"
	"github.com/pantalan/pantalan/internal/runtime/docker"
	"github.com/pantalan/pantalan/internal/service"
)

// volumeCaptureCmd answers one request on the owner-only systemd socket.
// Its state directory must remain root-owned; the caller sets no paths.
func volumeCaptureCmd(ctx context.Context, inv invocation) int {
	if len(inv.args) != 0 || os.Geteuid() != 0 {
		return 2
	}
	in := bufio.NewReader(inv.stdio.In)
	marker, err := in.Peek(1)
	if err != nil {
		return 1
	}
	if marker[0] == 'R' {
		_, _ = in.Discard(1)
		return localVolumeSet(ctx, inv, in)
	}
	var req service.VolumeCaptureRequest
	dec := json.NewDecoder(io.LimitReader(in, 1<<20))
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
		_, _ = in.Read(b[:])
		cancel()
	}()
	capture := docker.NewVolumeCapturer(docker.On(inv.world.DockerSocket), docker.VolumeCaptureStateDir)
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

func localVolumeSet(ctx context.Context, inv invocation, in io.Reader) int {
	req, body, err := nodelink.DecodeVolumeSetRequest(in)
	if err == nil {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		if req.Action != service.VolumeSetStage {
			go func() {
				var b [1]byte
				_, _ = body.Read(b[:])
				cancel()
			}()
		}
		node := docker.NewVolumeSets(docker.On(inv.world.DockerSocket))
		var reply service.VolumeSetReply
		reply, err = node.ReceiveVolumeSet(ctx, req, body)
		if err == nil {
			err = json.NewEncoder(inv.stdio.Out).Encode(reply)
		}
	}
	if err != nil {
		fmt.Fprintln(inv.stdio.Err, "Volume Restore:", err)
		return 1
	}
	return 0
}
