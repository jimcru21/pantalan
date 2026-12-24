package service

import (
	"context"
	"errors"

	"github.com/pantalan/pantalan/internal/domain"
)

var ErrHTTPAccessLogUnavailable = errors.New("HTTP Access Log is unavailable on the serving Node")

type HTTPAccessLogSnapshot struct {
	// Generation changes on enablement and proxy restart, invalidating a paused copy.
	Generation string
	Entries    []domain.HTTPAccessEntry
}

// HTTPAccessLogs is the proxy's in-memory recorder. The installation Node
// supports it; this slice does not enable capture on an added Node.
type HTTPAccessLogs interface {
	ReadHTTPAccessLog(app string) HTTPAccessLogSnapshot
	SetHTTPAccessApps(enabled map[string]bool)
}

func (n localNode) HTTPAccessLogs() (HTTPAccessLogs, error) {
	if logs, ok := n.router.(HTTPAccessLogs); ok {
		return logs, nil
	}
	return nil, ErrHTTPAccessLogUnavailable
}

func (n linkNode) HTTPAccessLogs() (HTTPAccessLogs, error) {
	return nil, ErrHTTPAccessLogUnavailable
}

// syncLocalHTTPAccessLogs keeps history for the same App even when its routes
// change. The caller holds changing, just as when handing over the routes.
func (s *Serving) syncLocalHTTPAccessLogs(ctx context.Context) {
	logs, err := s.deps.AppNodes.adapter(domain.FirstNodeID).HTTPAccessLogs()
	if err != nil {
		return
	}
	s.syncHTTPAccessApps(ctx, domain.FirstNodeID, logs)
}

func (s *Serving) syncHTTPAccessApps(ctx context.Context, node string, logs HTTPAccessLogs) {
	var enabled map[string]bool
	for id, app := range s.apps {
		if app.HTTPAccessCapture && s.Node(ctx, app) == node {
			if enabled == nil {
				enabled = make(map[string]bool)
			}
			enabled[id] = true
		}
	}
	logs.SetHTTPAccessApps(enabled)
}

func (s *Serving) HTTPAccessLog(ctx context.Context, id string) (node string, available, enabled bool, snapshot HTTPAccessLogSnapshot, err error) {
	s.changing.Lock()
	defer s.changing.Unlock()
	app, err := s.deps.Apps.GetApp(ctx, id)
	if err != nil {
		return "", false, false, snapshot, err
	}
	node = s.Node(ctx, app)
	logs, err := s.deps.AppNodes.adapter(node).HTTPAccessLogs()
	if errors.Is(err, ErrHTTPAccessLogUnavailable) {
		return node, false, false, snapshot, nil
	}
	if err != nil {
		return node, false, false, snapshot, err
	}
	if app.HTTPAccessCapture {
		snapshot = logs.ReadHTTPAccessLog(id)
	}
	return node, true, app.HTTPAccessCapture, snapshot, nil
}

func (s *Serving) SetHTTPAccessCapture(ctx context.Context, id string, enabled bool) error {
	s.changing.Lock()
	defer s.changing.Unlock()
	app, err := s.deps.Apps.GetApp(ctx, id)
	if err != nil {
		return err
	}
	node := s.Node(ctx, app)
	logs, err := s.deps.AppNodes.adapter(node).HTTPAccessLogs()
	if err != nil {
		return err
	}
	if app.HTTPAccessCapture != enabled {
		if err := s.deps.Apps.SetHTTPAccessCapture(ctx, id, enabled); err != nil {
			return err
		}
	}
	app.HTTPAccessCapture = enabled
	s.apps[id] = app
	s.syncHTTPAccessApps(ctx, node, logs)
	return nil
}
