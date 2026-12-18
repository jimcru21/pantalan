package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
	"time"
)

// NodeAgentVersion keeps every Node agent on Pantalan's version: one of
// another is sent Pantalan's binary to replace itself with.
type NodeAgentVersion struct {
	// Version is Pantalan's.
	Version string
	// Binary opens Pantalan's own binary.
	Binary func() (io.ReadCloser, error)
	// After times a replacement, and a Deployment's wait for a Node agent
	// to connect, out; nil means time.After.
	After func(time.Duration) <-chan time.Time
}

// nodeReplaceWait is how long a Node agent has to replace itself and
// connect again, running Pantalan's version.
const nodeReplaceWait = 2 * time.Minute

// replacement is a Node agent replacing itself with Pantalan's binary.
type replacement struct {
	from string        // the version it ran
	done chan struct{} // closed once it is over: replaced, or started again
	err  error         // why it failed; nil while it runs
}

// versionLocked notes that Node id's Node agent connected over link
// running version: when that is Pantalan's, the replacement it was in is
// over; otherwise a new one starts. s.mu is held.
func (s *NodeService) versionLocked(id, version string, link NodeLink) {
	if old := s.replacing[id]; old != nil {
		close(old.done)
		delete(s.replacing, id)
	}
	if version != s.agents.Version {
		r := &replacement{from: version, done: make(chan struct{})}
		s.replacing[id] = r
		go s.replace(id, link, r)
	}
	s.changedLocked()
}

// changedLocked wakes whoever waits on a replacement or for a Node agent
// to connect. s.mu is held.
func (s *NodeService) changedLocked() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// replace sends Pantalan's binary over link and waits for the Node agent
// to connect again running it; when it doesn't, r fails.
func (s *NodeService) replace(id string, link NodeLink, r *replacement) {
	deadline := s.agents.After(nodeReplaceWait)
	err := s.sendBinary(link)
	if err != nil {
		err = fmt.Errorf("couldn't replace itself: %w", err)
	} else {
		select {
		case <-r.done:
			return
		case <-deadline:
			err = fmt.Errorf("didn't connect again running it within %v", nodeReplaceWait)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.replacing[id] == r {
		r.err = fmt.Errorf("its Node agent runs %s, not Pantalan's %s, and %w. Set it up again", r.from, s.agents.Version, err)
		s.changedLocked()
	}
}

// sendBinary sends Pantalan's binary over link with its SHA-256, which
// the Node agent checks it against.
func (s *NodeService) sendBinary(link NodeLink) error {
	bin, err := s.agents.Binary()
	if err != nil {
		return err
	}
	h := sha256.New()
	size, err := io.Copy(h, bin)
	bin.Close()
	if err != nil {
		return err
	}
	if bin, err = s.agents.Binary(); err != nil {
		return err
	}
	defer bin.Close()
	// The link's end ends the send.
	return link.Replace(context.Background(), bin, size, hex.EncodeToString(h.Sum(nil)))
}

// replacementStatus is Node id's status while its Node agent replaces
// itself, or once that failed; ok is false when it does neither.
func (s *NodeService) replacementStatus(id string) (_ NodeStatus, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r := s.replacing[id]; {
	case r == nil:
		return NodeStatus{}, false
	case r.err != nil:
		why := r.err.Error()
		return NodeStatus{Level: NodeUnreachable, Reasons: []string{strings.ToUpper(why[:1]) + why[1:]}}, true
	}
	return NodeStatus{Level: NodeOff, Reasons: []string{"Its Node agent is replacing itself with Pantalan's version"}}, true
}

// onPantalansVersion waits while Node id's Node agent replaces itself,
// having called waiting once, and returns why it doesn't run Pantalan's
// version when its replacement failed.
func (s *NodeService) onPantalansVersion(ctx context.Context, id string, waiting func()) error {
	for said := false; ; said = true {
		s.mu.Lock()
		r, changed := s.replacing[id], s.changed
		var err error
		if r != nil {
			err = r.err
		}
		s.mu.Unlock()
		switch {
		case r == nil:
			return nil
		case err != nil:
			return err
		case !said:
			waiting()
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
