package docker

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"

	"github.com/pantalan/pantalan/internal/dockerengine"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// ReadLocalImages reads the image and all-state container lists from this engine.
func (d localImages) ReadLocalImages(ctx context.Context) (service.DockerInventory, error) {
	ctx, cancel := context.WithTimeout(ctx, dockerengine.Timeout)
	defer cancel()
	var out service.DockerInventory
	version, _, err := d.engine.Ping(ctx)
	if err != nil {
		return out, err
	}
	all := url.Values{"all": {"1"}}
	if err := d.engine.Get(ctx, version, "/images/json", all, &out.Images); err != nil {
		return out, err
	}
	var containers []struct {
		ID      string `json:"Id"`
		ImageID string
		Mounts  []struct{ Type, Name string }
	}
	if err := d.engine.Get(ctx, version, "/containers/json", all, &containers); err != nil {
		return out, err
	}
	out.Used = make(map[string]bool, len(containers))
	out.ContainerImages = make(map[string]string, len(containers))
	for _, c := range containers {
		out.Used[c.ImageID] = true
		out.ContainerImages[c.ID] = c.ImageID
		for _, mount := range c.Mounts {
			if mount.Type != "image" {
				continue
			}
			// Docker exposes the original reference in Name and a host path
			// in Source, not the ID resolved when the mount was created.
			if id := mountedImageID.FindStringSubmatch(mount.Name); id != nil {
				out.Used["sha256:"+id[1]] = true
			} else {
				out.UnresolvedImageMount = true
			}
		}
	}
	return out, nil
}

var mountedImageID = regexp.MustCompile(`^(?:sha256:)?([0-9a-f]{64})$`)

// ContainerImageID reads the immutable image ID of the exact container Docker started.
func (d localImages) ContainerImageID(ctx context.Context, container string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, dockerengine.Timeout)
	defer cancel()
	version, _, err := d.engine.Ping(ctx)
	if err != nil {
		return "", err
	}
	var result struct{ Image string }
	err = d.engine.Get(ctx, version, "/containers/"+url.PathEscape(container)+"/json", nil, &result)
	return result.Image, err
}

// RemoveLocalImage removes only the confirmed full ID. Docker can refuse
// in-use or multi-tag images; never retry against a mutable tag.
func (d localImages) RemoveLocalImage(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, dockerengine.Timeout)
	defer cancel()
	version, _, err := d.engine.Ping(ctx)
	if err != nil {
		return err
	}
	path := "/images/" + url.PathEscape(id)
	resp, err := d.engine.Do(ctx, http.MethodDelete, "/v"+version+path+"?force=false&noprune=true")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		io.Copy(io.Discard, resp.Body)
		return nil
	case http.StatusNotFound:
		return service.ErrLocalImageChanged
	case http.StatusConflict:
		return fmt.Errorf("%w: %w", domain.ErrConflict, dockerengine.ResponseError("remove Local image", resp))
	default:
		return dockerengine.ResponseError("remove Local image", resp)
	}
}

type localImages struct{ engine *dockerengine.Client }

// LocalImages uses the Engine API on Pantalan's own Node.
func LocalImages(socket string) service.ImageDocker {
	return localImages{engine: dockerengine.OnSocket(socket)}
}

// OpenLinkedImageDocker uses only the selected Node agent's Docker stream.
func OpenLinkedImageDocker(dial func(context.Context) (io.ReadWriteCloser, error)) service.ImageDocker {
	return localImages{engine: dockerengine.OnStream(dial)}
}
