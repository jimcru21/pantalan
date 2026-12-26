package service

import (
	"context"
	"errors"
	"io"
	"time"
)

type VolumeCaptureAction string

const (
	VolumeCaptureCheck   VolumeCaptureAction = "check"
	VolumeCapturePrepare VolumeCaptureAction = "prepare"
	VolumeCaptureRun     VolumeCaptureAction = "capture"
	VolumeCaptureFinish  VolumeCaptureAction = "finish"
	// Read and discard are the installed App Node helper's artifact requests.
	VolumeCaptureRead    VolumeCaptureAction = "read"
	VolumeCaptureDiscard VolumeCaptureAction = "discard"
)

type VolumeCaptureMount struct {
	ID, Name, Path string
}

// VolumeCaptureRequest never carries Recovery Keys, signing material or
// destination credentials. Run requires a matching durable Prepare on the Node.
type VolumeCaptureRequest struct {
	Action                               VolumeCaptureAction
	ID, AppID, DeploymentID, ContainerID string
	Volumes                              []VolumeCaptureMount
	Recipient                            string
	WasRunning, Resume                   bool
	Timeout                              time.Duration
	StartBefore                          time.Time `json:",omitzero"`
}

type VolumeCaptureReply struct {
	Problem     string
	TimedOut    bool      `json:",omitempty"`
	StartBefore time.Time `json:",omitzero"`
	PriorState  VolumeCapturePriorState
	Stopped     bool
	Bytes       int64
	CapturedAt  time.Time
}

func (n localNode) VolumeCapture(ctx context.Context, req VolumeCaptureRequest) (VolumeCaptureReply, error) {
	if n.volumeCapture == nil {
		return VolumeCaptureReply{Problem: "Volume capture is not available on the App Node"}, nil
	}
	return n.volumeCapture.VolumeCapture(ctx, req)
}

func (n linkNode) VolumeCapture(ctx context.Context, req VolumeCaptureRequest) (VolumeCaptureReply, error) {
	link, err := n.link()
	if err != nil {
		return VolumeCaptureReply{}, err
	}
	capture, ok := link.(VolumeCaptureNode)
	if !ok {
		return VolumeCaptureReply{Problem: "the App Node does not support Volume capture"}, nil
	}
	return capture.VolumeCapture(ctx, req)
}

var errVolumeCaptureArtifacts = errors.New("the App Node does not support staged Volume Backup artifacts")

func (n localNode) OpenVolumeCapture(ctx context.Context, app, id string) (io.ReadCloser, error) {
	if capture, ok := n.volumeCapture.(VolumeCaptureArtifacts); ok {
		return capture.OpenVolumeCapture(ctx, app, id)
	}
	return nil, errVolumeCaptureArtifacts
}

func (n localNode) DiscardVolumeCapture(ctx context.Context, app, id string) error {
	if capture, ok := n.volumeCapture.(VolumeCaptureArtifacts); ok {
		return capture.DiscardVolumeCapture(ctx, app, id)
	}
	return errVolumeCaptureArtifacts
}

func (n linkNode) volumeCaptureArtifacts() (VolumeCaptureArtifacts, error) {
	link, err := n.link()
	if err != nil {
		return nil, err
	}
	if capture, ok := link.(VolumeCaptureArtifacts); ok {
		return capture, nil
	}
	return nil, errVolumeCaptureArtifacts
}

func (n linkNode) OpenVolumeCapture(ctx context.Context, app, id string) (io.ReadCloser, error) {
	capture, err := n.volumeCaptureArtifacts()
	if err != nil {
		return nil, err
	}
	return capture.OpenVolumeCapture(ctx, app, id)
}

func (n linkNode) DiscardVolumeCapture(ctx context.Context, app, id string) error {
	capture, err := n.volumeCaptureArtifacts()
	if err != nil {
		return err
	}
	return capture.DiscardVolumeCapture(ctx, app, id)
}
