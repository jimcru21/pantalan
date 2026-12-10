package httpapi_test

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/nodeinfo"
	"github.com/pantalan/pantalan/internal/service"
)

// The Node's status, checked in the background by the rule GET
// /api/v1/node answers with, records a Notification each time it gets
// worse, with no hourly limit.

// nodeWatch is the background check of the Node's status, its ticks in
// the test's hands.
type nodeWatch struct {
	ticks chan time.Time
}

// watchNodeStatus starts the check, as Pantalan does at its start, and
// returns once its first check has ended.
func (s *seam) watchNodeStatus() *nodeWatch {
	s.t.Helper()
	ctx, cancel := context.WithCancel(s.t.Context())
	w, done := &nodeWatch{ticks: make(chan time.Time)}, make(chan struct{})
	go func() {
		defer close(done)
		service.WatchNodeStatus(ctx, service.NodeWatchDeps{
			Node:          &nodeinfo.StatusReader{Host: s.host, Docker: s.docker, Now: s.clock.Now},
			Notifications: s.notifications,
			Hostname:      "node",
			Log:           slog.New(slog.DiscardHandler),
		}, w.ticks)
	}()
	s.t.Cleanup(sync.OnceFunc(func() { cancel(); <-done }))
	w.tick()
	return w
}

// tick runs a check and returns once it has ended.
func (w *nodeWatch) tick() {
	w.ticks <- time.Time{}
	w.ticks <- time.Time{}
}

// lowMemory gives the Node under 10% memory available, a warning.
func lowMemory(s *seam) {
	s.host.set(nodeinfo.Snapshot{History: []nodeinfo.Sample{sample(25, true, 0)}})
}

func dockerDown(s *seam) {
	s.docker.change(func(d *fakeDocker) { d.down = errors.New("connection refused") })
}

func TestTheNodeStatusGettingWorseNotifiesEachTimeWithItsReasons(t *testing.T) {
	s := newSeam(t)
	healthyNode(s)
	w := s.watchNodeStatus()
	s.wantNoNotification("while the Node is healthy")

	lowMemory(s)
	w.tick()
	n := s.onlyNotification("after ok to warning")
	if n.Kind != "node_status_worse" || n.Subject.ID != "node" || n.Subject.Name != "node" || n.Message != "node has a warning: Memory has under 10% available" {
		t.Errorf("Notification = %+v, want a node_status_worse of node, with its warning", n)
	}

	s.clock.advance(2 * time.Minute)
	dockerDown(s)
	w.tick()
	ns := s.listNotifications()
	if len(ns) != 2 || ns[0].Message != "node has a problem: Docker unreachable: connection refused; Memory has under 10% available" {
		t.Fatalf("Notifications after warning to problem = %+v, want a second, with its reasons", ns)
	}

	for range 3 {
		s.clock.advance(time.Minute)
		w.tick()
	}
	if ns := s.listNotifications(); len(ns) != 2 {
		t.Errorf("Notifications while it stays a problem = %+v, want still 2", ns)
	}

	// Better, then worse again: no hourly limit. Docker is read once a
	// minute.
	s.docker.change(func(d *fakeDocker) { d.down = nil })
	s.clock.advance(time.Minute)
	w.tick()
	dockerDown(s)
	s.clock.advance(time.Minute)
	w.tick()
	if ns := s.listNotifications(); len(ns) != 3 {
		t.Errorf("Notifications after it got better and worse again = %+v, want 3", ns)
	}
}

func TestTheBackgroundCheckReadsDockerAtMostOnceAMinute(t *testing.T) {
	s := newSeam(t)
	healthyNode(s)
	w := s.watchNodeStatus()

	// Every host sample for the rest of the minute.
	for range 11 {
		s.clock.advance(nodeinfo.SampleInterval)
		w.tick()
	}
	if got := s.docker.summaryReads(); got != 1 {
		t.Errorf("Docker read %d times in its first minute, want once", got)
	}

	s.clock.advance(nodeinfo.SampleInterval)
	w.tick()
	if got := s.docker.summaryReads(); got != 2 {
		t.Errorf("Docker read %d times once the minute is up, want twice", got)
	}
}

func TestANodeAlreadyWorseWhenPantalanStartsNotifiesOnce(t *testing.T) {
	s := newSeam(t)
	healthyNode(s)
	lowMemory(s)

	w := s.watchNodeStatus()
	w.tick()

	if n := s.onlyNotification("after starting at a warning"); n.Kind != "node_status_worse" {
		t.Errorf("Notification = %+v, want a node_status_worse", n)
	}
}

func TestANodeWithNoInformationYetDoesNotNotify(t *testing.T) {
	s := newSeam(t)
	dockerDown(s) // the host has no sample yet

	s.watchNodeStatus().tick()

	s.wantNoNotification("before the first host sample")
}
