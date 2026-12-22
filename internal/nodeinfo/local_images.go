package nodeinfo

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// ReadLocalImages reads the image and all-state container lists from this engine.
func (d *Docker) ReadLocalImages(ctx context.Context) (service.DockerInventory, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	var out service.DockerInventory
	version, _, err := d.ping(ctx)
	if err != nil {
		return out, err
	}
	all := url.Values{"all": {"1"}}
	if err := d.get(ctx, version, "/images/json", all, &out.Images); err != nil {
		return out, err
	}
	var containers []struct {
		ID      string `json:"Id"`
		ImageID string
	}
	if err := d.get(ctx, version, "/containers/json", all, &containers); err != nil {
		return out, err
	}
	out.Used = make(map[string]bool, len(containers))
	out.ContainerImages = make(map[string]string, len(containers))
	for _, c := range containers {
		out.Used[c.ImageID] = true
		out.ContainerImages[c.ID] = c.ImageID
	}
	return out, nil
}

// ContainerImageID reads the immutable image ID of the exact container Docker started.
func (d *Docker) ContainerImageID(ctx context.Context, container string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	version, _, err := d.ping(ctx)
	if err != nil {
		return "", err
	}
	var result struct{ Image string }
	err = d.get(ctx, version, "/containers/"+url.PathEscape(container)+"/json", nil, &result)
	return result.Image, err
}

// RemoveLocalImage removes only the confirmed full ID. Docker can refuse
// in-use or multi-tag images; never retry against a mutable tag.
func (d *Docker) RemoveLocalImage(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	version, _, err := d.ping(ctx)
	if err != nil {
		return err
	}
	path := "/images/" + url.PathEscape(id)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, "http://docker/v"+version+path+"?force=false&noprune=true", nil)
	if err != nil {
		return err
	}
	resp, err := d.client.Do(req)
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
		return fmt.Errorf("%w: %w", domain.ErrConflict, engineError("remove Local image", resp))
	default:
		return engineError("remove Local image", resp)
	}
}

// OpenLinkedImageDocker uses only the selected Node agent's Docker stream.
func OpenLinkedImageDocker(dial func(context.Context) (io.ReadWriteCloser, error)) service.ImageDocker {
	return &Docker{client: &http.Client{Transport: dockerStream(dial)}}
}

type dockerStream func(context.Context) (io.ReadWriteCloser, error)

func (dial dockerStream) RoundTrip(request *http.Request) (*http.Response, error) {
	stream, err := dial(request.Context())
	if err != nil {
		return nil, err
	}
	req := *request
	req.Close = true
	if err := req.Write(stream); err != nil {
		stream.Close()
		return nil, err
	}
	resp, err := http.ReadResponse(bufio.NewReader(stream), &req)
	if err != nil {
		stream.Close()
		return nil, err
	}
	resp.Body = streamedBody{Reader: resp.Body, Closer: stream}
	return resp, nil
}

type streamedBody struct {
	io.Reader
	io.Closer
}
