package service

import (
	"context"
	"time"
)

type VolumeCaptureAction string

const (
	VolumeCaptureCheck   VolumeCaptureAction = "check"
	VolumeCapturePrepare VolumeCaptureAction = "prepare"
	VolumeCaptureRun     VolumeCaptureAction = "capture"
	VolumeCaptureFinish  VolumeCaptureAction = "finish"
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
}

type VolumeCaptureReply struct {
	Problem    string
	PriorState VolumeCapturePriorState
	Stopped    bool
	Bytes      int64
	CapturedAt time.Time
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
