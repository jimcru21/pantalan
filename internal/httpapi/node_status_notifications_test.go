package httpapi_test

import (
	"errors"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/nodeinfo"
)

// The Node's status, checked in the background by the rule GET
// /api/v1/node answers with, records a Notification each time it gets
// worse, with no hourly limit.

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
	tick(s.nodeTicks)
	s.wantNoNotification("while the Node is healthy")

	lowMemory(s)
	tick(s.nodeTicks)
	n := s.onlyNotification("after ok to warning")
	if n.Kind != "node_status_worse" || n.Subject.ID != "node" || n.Subject.Name != "node" || n.Message != "node has a warning: Memory has under 10% available" {
		t.Errorf("Notification = %+v, want a node_status_worse of node, with its warning", n)
	}

	s.clock.advance(2 * time.Minute)
	dockerDown(s)
	tick(s.nodeTicks)
	ns := s.listNotifications()
	if len(ns) != 2 || ns[0].Message != "node has a problem: Docker unreachable: connection refused; Memory has under 10% available" {
		t.Fatalf("Notifications after warning to problem = %+v, want a second, with its reasons", ns)
	}

	for range 3 {
		s.clock.advance(time.Minute)
		tick(s.nodeTicks)
	}
	if ns := s.listNotifications(); len(ns) != 2 {
		t.Errorf("Notifications while it stays a problem = %+v, want still 2", ns)
	}

	// Better, then worse again: no hourly limit. Docker is read once a
	// minute.
	s.docker.change(func(d *fakeDocker) { d.down = nil })
	s.clock.advance(time.Minute)
	tick(s.nodeTicks)
	dockerDown(s)
	s.clock.advance(time.Minute)
	tick(s.nodeTicks)
	if ns := s.listNotifications(); len(ns) != 3 {
		t.Errorf("Notifications after it got better and worse again = %+v, want 3", ns)
	}
}

func TestTheBackgroundCheckReadsDockerAtMostOnceAMinute(t *testing.T) {
	s := newSeam(t)
	healthyNode(s)
	tick(s.nodeTicks)

	// Every host sample for the rest of the minute.
	for range 11 {
		s.clock.advance(nodeinfo.SampleInterval)
		tick(s.nodeTicks)
	}
	if got := s.docker.summaryReads(); got != 1 {
		t.Errorf("Docker read %d times in its first minute, want once", got)
	}

	s.clock.advance(nodeinfo.SampleInterval)
	tick(s.nodeTicks)
	if got := s.docker.summaryReads(); got != 2 {
		t.Errorf("Docker read %d times once the minute is up, want twice", got)
	}
}

func TestANodeAlreadyWorseWhenPantalanStartsNotifiesOnce(t *testing.T) {
	s := newSeam(t)
	healthyNode(s)
	lowMemory(s)

	tick(s.nodeTicks)
	tick(s.nodeTicks)

	if n := s.onlyNotification("after starting at a warning"); n.Kind != "node_status_worse" {
		t.Errorf("Notification = %+v, want a node_status_worse", n)
	}
}

func TestANodeWithNoInformationYetDoesNotNotify(t *testing.T) {
	s := newSeam(t)
	dockerDown(s) // the host has no sample yet

	tick(s.nodeTicks)

	s.wantNoNotification("before the first host sample")
}
