package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"

	"github.com/pantalan/pantalan/internal/service"
)

// LocalVolumeSets uses the same owner-only socket as capture. Development
// installations that can already access Docker's storage run it directly.
func LocalVolumeSets(r *Runtime) service.VolumeSetNode {
	if _, err := os.Stat(VolumeCaptureSocket); os.IsNotExist(err) {
		return NewVolumeSets(r)
	}
	return volumeSetHelper{}
}

// LocalVolumeSetSpace measures the same filesystem the privileged restore
// helper stages into. The unprivileged controller cannot traverse Docker's root.
func LocalVolumeSetSpace(ctx context.Context, node service.VolumeSetNode) (service.VolumeRestoreSpace, error) {
	reply, err := node.VolumeSet(ctx, service.VolumeSetRequest{Action: service.VolumeSetSpace}, nil)
	if err != nil {
		return service.VolumeRestoreSpace{}, err
	}
	if reply.Problem != "" {
		return service.VolumeRestoreSpace{}, fmt.Errorf("read Volume Restore capacity: %s", reply.Problem)
	}
	if reply.Space == nil {
		return service.VolumeRestoreSpace{}, fmt.Errorf("the local Volume helper did not report filesystem capacity")
	}
	return *reply.Space, nil
}

type volumeSetHelper struct{}

func (volumeSetHelper) VolumeSet(ctx context.Context, req service.VolumeSetRequest, archive service.VolumeRestoreArchive) (reply service.VolumeSetReply, err error) {
	header, err := json.Marshal(req)
	if err != nil {
		return reply, err
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", VolumeCaptureSocket)
	if err != nil {
		return reply, fmt.Errorf("contact the local Volume helper: %w", err)
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	if _, err = conn.Write(append([]byte{'R'}, header...)); err != nil {
		return reply, err
	}
	var written <-chan error
	if archive != nil {
		done := make(chan error, 1)
		written = done
		go func() {
			err := archive.WriteArchive(ctx, conn)
			if err == nil {
				err = conn.(*net.UnixConn).CloseWrite()
			} else {
				_ = conn.Close()
			}
			done <- err
		}()
	}
	err = json.NewDecoder(io.LimitReader(conn, 1<<20)).Decode(&reply)
	if written != nil {
		_ = conn.Close()
		if sendErr := <-written; sendErr != nil && reply.Problem == "" {
			err = sendErr
		}
	}
	if ctx.Err() != nil {
		return reply, ctx.Err()
	}
	return reply, err
}
