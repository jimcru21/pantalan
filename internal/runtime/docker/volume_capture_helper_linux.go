package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"

	"github.com/pantalan/pantalan/internal/service"
)

const (
	VolumeCaptureSocket   = "/run/pantalan-volume-capture.sock"
	VolumeCaptureStateDir = "/var/lib/pantalan-volume-staging"
)

// LocalVolumeCapturer uses the installed root helper when present. A
// development install with direct access to Docker's files needs no helper.
func LocalVolumeCapturer(r *Runtime, dataDir string) service.VolumeCaptureNode {
	if _, err := os.Stat(VolumeCaptureSocket); os.IsNotExist(err) {
		return NewVolumeCapturer(r, dataDir)
	}
	return volumeCaptureHelper{}
}

type volumeCaptureHelper struct{}

func (volumeCaptureHelper) VolumeCapture(ctx context.Context, req service.VolumeCaptureRequest) (reply service.VolumeCaptureReply, err error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", VolumeCaptureSocket)
	if err != nil {
		return reply, fmt.Errorf("contact the local Volume capture helper: %w", err)
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	if err = json.NewEncoder(conn).Encode(req); err == nil {
		err = json.NewDecoder(io.LimitReader(conn, 1<<20)).Decode(&reply)
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		err = fmt.Errorf("local Volume capture helper: %w", err)
	}
	return reply, err
}

type volumeCaptureConn struct {
	net.Conn
	stop func() bool
}

func (c volumeCaptureConn) Close() error {
	c.stop()
	return c.Conn.Close()
}

func (volumeCaptureHelper) OpenVolumeCapture(ctx context.Context, app, id string) (io.ReadCloser, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", VolumeCaptureSocket)
	if err != nil {
		return nil, err
	}
	stream := volumeCaptureConn{Conn: conn, stop: context.AfterFunc(ctx, func() { conn.Close() })}
	req := service.VolumeCaptureRequest{Action: service.VolumeCaptureRead, AppID: app, ID: id}
	if err := json.NewEncoder(stream).Encode(req); err != nil {
		stream.Close()
		return nil, err
	}
	var ready [1]byte
	if _, err := io.ReadFull(stream, ready[:]); err != nil || ready[0] != 1 {
		stream.Close()
		return nil, errors.New("the local Volume capture helper could not open staging")
	}
	return stream, nil
}

func (h volumeCaptureHelper) DiscardVolumeCapture(ctx context.Context, app, id string) error {
	reply, err := h.VolumeCapture(ctx, service.VolumeCaptureRequest{Action: service.VolumeCaptureDiscard, AppID: app, ID: id})
	if err == nil && reply.Problem != "" {
		err = errors.New(reply.Problem)
	}
	return err
}
