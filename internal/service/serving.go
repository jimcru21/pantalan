package service

import (
	"context"
	"sync"

	"github.com/pantalan/pantalan/internal/domain"
)

// Serving is where each App's Domains are served: on the App Node its
// App is live on, or its Project's App Node when nothing is live. A
// stopped App still has a live Deployment, so it counts as live. Routes
// and Certificates both follow it, so an App moving to another App Node
// keeps both on the one serving it until it is live on the new one.
//
// It is kept in memory: the Deployer sets it at go-live, before any
// Certificate work starts, and rebuilds it at startup (Recover), before
// Certificates are taken up. Reading it never waits for a route change,
// an App Node or Cloudflare.
type Serving struct {
	projects ProjectRepository
	mu       sync.Mutex
	// live is, by App ID, its live Deployment's App Node and upstream.
	live map[string]liveRoute
}

// NewServing has Apps with nothing live served on their Project's App
// Node, read from projects; nil serves those on the first Node.
func NewServing(projects ProjectRepository) *Serving {
	return &Serving{projects: projects, live: map[string]liveRoute{}}
}

// Node is the App Node app's Domains are served on.
func (s *Serving) Node(ctx context.Context, app domain.App) string {
	if live, ok := s.route(app.ID); ok {
		return live.node
	}
	return projectNode(ctx, s.projects, app.ProjectID)
}

// route is where the App with ID appID is live, false when nothing is.
func (s *Serving) route(appID string) (liveRoute, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	live, ok := s.live[appID]
	return live, ok
}

// set has the App with ID appID live at r; a zero r, nowhere.
func (s *Serving) set(appID string, r liveRoute) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r == (liveRoute{}) {
		delete(s.live, appID)
	} else {
		s.live[appID] = r
	}
}

// liveOn is the IDs of the Apps live on App Node node.
func (s *Serving) liveOn(node string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	for id, live := range s.live {
		if live.node == node {
			ids = append(ids, id)
		}
	}
	return ids
}
