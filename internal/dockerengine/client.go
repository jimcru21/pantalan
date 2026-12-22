// Package dockerengine speaks the Engine API over a local socket or a pinned Node stream.
package dockerengine

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// MaxAPIVersion is the newest Docker Engine API version Pantalan knows.
// Docker negotiates down to it: requests use the version /_ping reports,
// capped at this one.
const MaxAPIVersion = "1.56"

// Timeout bounds every Engine API call except streams, so a hung
// daemon can't hang a Dashboard request.
const Timeout = 5 * time.Second

type Client struct{ http *http.Client }

func OnSocket(socket string) *Client {
	var dialer net.Dialer
	return &Client{http: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socket)
		},
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
	}}}
}

func OnStream(dial func(context.Context) (io.ReadWriteCloser, error)) *Client {
	return &Client{http: &http.Client{Transport: dockerStream(dial)}}
}

// Ping calls /_ping and returns the API version to use and the daemon's.
func (c *Client) Ping(ctx context.Context) (use, daemon string, err error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	resp, err := c.Do(ctx, http.MethodGet, "/_ping")
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("docker: ping: %s", resp.Status)
	}
	daemon = resp.Header.Get("Api-Version")
	if _, _, ok := ParseAPIVersion(daemon); !ok {
		return "", "", fmt.Errorf("docker: ping reported API version %q", daemon)
	}
	return capAPIVersion(daemon), daemon, nil
}

// capAPIVersion is v, or MaxAPIVersion when v is newer.
func capAPIVersion(v string) string {
	maj, mnr, _ := ParseAPIVersion(v)
	capMaj, capMin, _ := ParseAPIVersion(MaxAPIVersion)
	if maj > capMaj || maj == capMaj && mnr > capMin {
		return MaxAPIVersion
	}
	return v
}

func ParseAPIVersion(v string) (major, minor int, ok bool) {
	a, b, found := strings.Cut(v, ".")
	major, err1 := strconv.Atoi(a)
	minor, err2 := strconv.Atoi(b)
	return major, minor, found && err1 == nil && err2 == nil
}

// Get decodes the JSON answer to GET /v<version><path>. It gives up
// after Timeout unless ctx has a deadline of its own.
func (c *Client) Get(ctx context.Context, version, path string, query url.Values, out any) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, Timeout)
		defer cancel()
	}
	p := path
	if version != "" {
		p = "/v" + version + path
	}
	if len(query) > 0 {
		p += "?" + query.Encode()
	}
	resp, err := c.Do(ctx, http.MethodGet, p)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ResponseError(path, resp)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("docker: %s: %w", path, err)
	}
	return nil
}

func (c *Client) Do(ctx context.Context, method, pathAndQuery string) (*http.Response, error) {
	// The host is a placeholder: the transport always dials the socket.
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+pathAndQuery, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("docker: %w", err)
	}
	return resp, nil
}

// ResponseError is the daemon's {"message": ...} for a failed call.
func ResponseError(path string, resp *http.Response) error {
	var body struct{ Message string }
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if json.Unmarshal(data, &body) != nil || body.Message == "" {
		body.Message = strings.TrimSpace(string(data))
	}
	return fmt.Errorf("docker: %s: %s: %s", path, resp.Status, body.Message)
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
