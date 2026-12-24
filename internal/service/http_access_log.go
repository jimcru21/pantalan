package service

import (
	"context"
	"errors"
	"maps"

	"github.com/pantalan/pantalan/internal/domain"
)

var ErrHTTPAccessLogUnavailable = errors.New("HTTP Access Log is unavailable on the serving Node")

type HTTPAccessLogSnapshot struct {
	// Current means the recorder matches the requested capture session.
	Current bool
	// Generation changes on enablement and proxy restart, invalidating a paused copy.
	Generation string
	Entries    []domain.HTTPAccessEntry
}

// HTTPAccessLogs is the proxy's in-memory recorder. A session change discards
// old rows; reading with the wrong session never returns them.
type HTTPAccessLogs interface {
	ReadHTTPAccessLog(app, session string) HTTPAccessLogSnapshot
	SetHTTPAccessApps(sessions map[string]string)
}

func (n localNode) ReadHTTPAccessLog(_ context.Context, app, session string) (HTTPAccessLogSnapshot, error) {
	if logs, ok := n.router.(HTTPAccessLogs); ok {
		return logs.ReadHTTPAccessLog(app, session), nil
	}
	return HTTPAccessLogSnapshot{}, ErrHTTPAccessLogUnavailable
}

func (n localNode) SyncHTTPAccessApps(_ context.Context, sessions map[string]string) error {
	if logs, ok := n.router.(HTTPAccessLogs); ok {
		logs.SetHTTPAccessApps(sessions)
		return nil
	}
	return ErrHTTPAccessLogUnavailable
}

type httpAccessLink interface {
	ReadHTTPAccessLog(context.Context, string, string) (HTTPAccessLogSnapshot, error)
	SyncHTTPAccessApps(context.Context, map[string]string) error
}

func (n linkNode) ReadHTTPAccessLog(ctx context.Context, app, session string) (snapshot HTTPAccessLogSnapshot, err error) {
	err = n.short(ctx, func(ctx context.Context, link NodeLink) error {
		logs, ok := link.(httpAccessLink)
		if !ok {
			return ErrHTTPAccessLogUnavailable
		}
		snapshot, err = logs.ReadHTTPAccessLog(ctx, app, session)
		return err
	})
	return
}

func (n linkNode) SyncHTTPAccessApps(ctx context.Context, sessions map[string]string) error {
	return n.short(ctx, func(ctx context.Context, link NodeLink) error {
		logs, ok := link.(httpAccessLink)
		if !ok {
			return ErrHTTPAccessLogUnavailable
		}
		return logs.SyncHTTPAccessApps(ctx, sessions)
	})
}

type httpCaptureSession struct{ node, id string }

// The first Node also restores capture for Apps without a live Deployment.
// Added Nodes reconcile every assigned App when they connect.
func (s *Serving) restoreHTTPAccess(ctx context.Context, apps []domain.App) {
	s.changing.Lock()
	defer s.changing.Unlock()
	for _, app := range apps {
		if app.HTTPAccessCapture {
			s.apps[app.ID] = app
		}
	}
	node := domain.FirstNodeID
	_ = s.syncHTTPAccessApps(ctx, node, s.deps.AppNodes.adapter(node))
}

// Only the preference is persisted. Keep a session across Deployments on one
// Node, never across moves, toggle cycles, or controller restarts.
func (s *Serving) captureSession(app domain.App, node string) string {
	if !app.HTTPAccessCapture {
		return ""
	}
	session := s.httpCapture[app.ID]
	if session.node != node {
		session = httpCaptureSession{node, domain.NewID()}
		s.httpCapture[app.ID] = session
	}
	return session.id
}

// The caller holds changing, just as when handing over the routes.
func (s *Serving) syncHTTPAccessApps(ctx context.Context, node string, target AppNode) error {
	var sessions map[string]string
	for id, app := range s.apps {
		if app.HTTPAccessCapture && s.Node(ctx, app) == node {
			if sessions == nil {
				sessions = make(map[string]string)
			}
			sessions[id] = s.captureSession(app, node)
		}
	}
	err := target.SyncHTTPAccessApps(ctx, sessions)
	switch {
	case err == nil:
		delete(s.pendingCapture, node)
		if len(sessions) == 0 {
			delete(s.httpCaptureNodes, node)
		} else {
			s.httpCaptureNodes[node] = sessions
		}
	case errors.Is(err, ErrHTTPAccessLogUnavailable):
		delete(s.pendingCapture, node) // Reached syncs again after an upgrade.
	default:
		// The policy may have reached the proxy even if its answer did not.
		s.rememberHTTPAccessApps(node, sessions)
		s.pendingCapture[node] = true
	}
	return err
}

func (s *Serving) rememberHTTPAccessApps(node string, sessions map[string]string) {
	if known := s.httpCaptureNodes[node]; known != nil {
		maps.Copy(known, sessions)
	} else if len(sessions) > 0 {
		s.httpCaptureNodes[node] = sessions
	}
}

func (s *Serving) mayStillCapture(id string) bool {
	for _, apps := range s.httpCaptureNodes {
		if _, ok := apps[id]; ok {
			return true
		}
	}
	return false
}

type httpAccessPolicy struct {
	node, session string
	enabled       bool
}

func (s *Serving) httpAccessPolicy(ctx context.Context, id string) (httpAccessPolicy, error) {
	app, err := s.deps.Apps.GetApp(ctx, id)
	if err != nil {
		return httpAccessPolicy{}, err
	}
	node := s.Node(ctx, app)
	return httpAccessPolicy{node, s.captureSession(app, node), app.HTTPAccessCapture}, nil
}

func (s *Serving) HTTPAccessLog(ctx context.Context, id string) (node string, available, enabled bool, snapshot HTTPAccessLogSnapshot, err error) {
	s.changing.Lock()
	before, err := s.httpAccessPolicy(ctx, id)
	s.changing.Unlock()
	if err != nil {
		return "", false, false, snapshot, err
	}

	rows, readErr := s.deps.AppNodes.adapter(before.node).ReadHTTPAccessLog(ctx, id, before.session)

	s.changing.Lock()
	defer s.changing.Unlock()
	now, err := s.httpAccessPolicy(ctx, id)
	if err != nil {
		return "", false, false, snapshot, err
	}
	if readErr != nil || !rows.Current || now != before || !now.enabled && s.mayStillCapture(id) {
		return now.node, false, now.enabled, snapshot, nil
	}
	return now.node, true, now.enabled, rows, nil
}

// SetHTTPAccessCapture saves the preference even if the serving Node cannot
// confirm it yet. Reached and the retry loop apply the latest saved policy.
func (s *Serving) SetHTTPAccessCapture(ctx context.Context, id string, enabled bool) (confirmed bool, err error) {
	s.changing.Lock()
	defer s.changing.Unlock()
	app, err := s.deps.Apps.GetApp(ctx, id)
	if err != nil {
		return false, err
	}
	node := s.Node(ctx, app)
	target := s.deps.AppNodes.adapter(node)
	if app.HTTPAccessCapture != enabled {
		if err := s.deps.Apps.SetHTTPAccessCapture(ctx, id, enabled); err != nil {
			return false, err
		}
		delete(s.httpCapture, id)
	}
	app.HTTPAccessCapture = enabled
	s.apps[id] = app
	err = s.syncHTTPAccessApps(context.WithoutCancel(ctx), node, target)
	return err == nil && (enabled || !s.mayStillCapture(id)), nil
}
