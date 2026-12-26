package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// VolumeRestoreContainer reads only the stored Deployment container's mounts
// and whether it's running. A lost container is a valid restore target.
func (r *Runtime) VolumeRestoreContainer(ctx context.Context, containerID string) (service.VolumeRestoreContainer, error) {
	out, err := r.inspectState(ctx, containerID, `{"running":{{json .State.Running}},"mounts":{{json .Mounts}}}`)
	if errors.Is(err, domain.ErrNotFound) {
		return service.VolumeRestoreContainer{}, nil
	}
	if err != nil {
		return service.VolumeRestoreContainer{}, err
	}
	var state struct {
		Running bool
		Mounts  []struct{ Type, Name, Destination string }
	}
	if err := json.Unmarshal([]byte(out), &state); err != nil {
		return service.VolumeRestoreContainer{}, fmt.Errorf("decode Volume mounts: %w", err)
	}
	container := service.VolumeRestoreContainer{ContainerPresent: true, Running: state.Running}
	for _, m := range state.Mounts {
		if m.Type == "volume" {
			container.Mounts = append(container.Mounts, service.Mount{Volume: m.Name, Path: m.Destination})
		}
	}
	return container, nil
}
