// Package health decides when a freshly started container can take traffic.
package health

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type HTTP struct {
	Path     string
	Timeout  time.Duration // total time to wait for the app to come up
	Interval time.Duration
	Client   *http.Client
}

func NewHTTP() HTTP {
	return HTTP{
		Path:     "/",
		Timeout:  60 * time.Second,
		Interval: time.Second,
		Client:   &http.Client{Timeout: 5 * time.Second},
	}
}

// Wait polls the container directly. A declared readiness path must return
// 2xx without redirects; the default probe only checks that it answers.
func (h HTTP) Wait(ctx context.Context, upstream string) error {
	ctx, cancel := context.WithTimeout(ctx, h.Timeout)
	defer cancel()
	ticker := time.NewTicker(h.Interval)
	defer ticker.Stop()

	host, path, readiness := strings.Cut(upstream, "/")
	client := h.Client
	if readiness {
		path = "/" + path
		direct := *client
		direct.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &direct
	} else {
		path = h.Path
	}
	url := "http://" + host + path
	var lastErr error
	for {
		lastErr = probe(ctx, client, url, readiness)
		if lastErr == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s not healthy after %s: %w", upstream, h.Timeout, lastErr)
		case <-ticker.C:
		}
	}
}

func probe(ctx context.Context, client *http.Client, url string, readiness bool) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	closeErr := resp.Body.Close()
	if resp.StatusCode >= 500 || readiness && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		return errors.Join(fmt.Errorf("status %d", resp.StatusCode), closeErr)
	}
	return nil
}
