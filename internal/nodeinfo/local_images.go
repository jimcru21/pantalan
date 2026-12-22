package nodeinfo

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/url"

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
	var containers []struct{ ImageID string }
	if err := d.get(ctx, version, "/containers/json", all, &containers); err != nil {
		return out, err
	}
	out.Used = make(map[string]bool, len(containers))
	for _, c := range containers {
		out.Used[c.ImageID] = true
	}
	return out, nil
}

// ReadLinkedImages reads Docker over the selected Node agent's byte stream.
func ReadLinkedImages(ctx context.Context, dial func(context.Context) (io.ReadWriteCloser, error)) (service.DockerInventory, error) {
	d := Docker{client: &http.Client{Transport: dockerStream(dial)}}
	return d.ReadLocalImages(ctx)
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
