// Package health decides when a freshly started container can take traffic.
package health

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/pantalan/pantalan/internal/service"
)

const (
	interval     = time.Second
	requestLimit = 5 * time.Second
)

type HTTP struct {
	Client       *http.Client
	checkStartup func(context.Context, string) error
}

func NewHTTP(checkStartup func(context.Context, string) error) HTTP {
	return HTTP{Client: &http.Client{}, checkStartup: checkStartup}
}

func (h HTTP) Wait(ctx context.Context, check service.HTTPProbe) error {
	budget := check.Policy.Grace() + check.Policy.Timeout()
	deadline := time.Now().Add(budget)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	ctx, fail := context.WithCancelCause(ctx)
	defer fail(nil)

	if check.ContainerID != "" {
		if err := h.checkStartup(ctx, check.ContainerID); err != nil {
			return err
		}
		// Check Docker even while a request is stalled. A restart can leave
		// the replacement listening again by the time the request returns.
		go func() {
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if err := h.checkStartup(ctx, check.ContainerID); err != nil {
						fail(err)
						return
					}
				}
			}
		}()
	}

	path := check.Policy.Path
	strict := path != ""
	client := h.Client
	if strict {
		direct := *client
		direct.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &direct
	} else {
		path = "/"
	}
	target := "http://" + check.Upstream + path
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var lastErr error
	for ctx.Err() == nil && time.Now().Before(deadline) {
		lastErr = probe(ctx, client, target, strict)
		if lastErr == nil {
			if check.ContainerID != "" {
				if err := h.checkStartup(ctx, check.ContainerID); err != nil && ctx.Err() == nil {
					return err
				}
			}
			if ctx.Err() == nil && time.Now().Before(deadline) {
				return nil
			}
			break
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	cause := context.Cause(ctx)
	if cause != nil && cause != context.DeadlineExceeded {
		return cause
	}
	if lastErr == nil {
		lastErr = context.DeadlineExceeded
	}
	return fmt.Errorf("not healthy after %s: %w", budget, lastErr)
}

func probe(ctx context.Context, client *http.Client, url string, strict bool) error {
	ctx, cancel := context.WithTimeout(ctx, requestLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 500 || strict && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}
