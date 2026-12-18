package service

import (
	"context"
	"fmt"
	"io"
	"math"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"

	"github.com/pantalan/pantalan/internal/domain"
)

// Turns is who may work on each Node, and when. Some work runs alone on
// its Node: a Node refresh, and putting the Build Node's pinned containers
// back on their pins. It starts once the work already there has ended, and
// until it ends new work on that Node waits (a Deployment, a build) or is
// refused (Database work). A Node's turns are first come, first served, so
// that holds from when the work that runs alone starts to wait; Nodes don't
// hold each other up. Nothing ever runs alone on the Node Pantalan is
// installed on, so work there always starts at once.
type Turns struct {
	now   func() time.Time
	after func(time.Duration) <-chan time.Time
	mu    sync.Mutex
	gates map[string]*semaphore.Weighted // by Node ID; see wholeGate
}

// wholeGate is the weight of a Node's gate: work that runs alone takes all
// of it, any other work one share.
const wholeGate = math.MaxInt32

// NewTurns measures how long each Deployment works and waits on now, and
// times its build time limit with after.
func NewTurns(now func() time.Time, after func(time.Duration) <-chan time.Time) *Turns {
	return &Turns{now: now, after: after, gates: map[string]*semaphore.Weighted{}}
}

// Alone runs f alone on Node id: once the work there has ended, holding or
// refusing new work until f has ended. It returns f's error, or ctx's when
// ctx ends while it waits.
func (t *Turns) Alone(ctx context.Context, id string, f func() error) error {
	gate := t.gate(id)
	if err := gate.Acquire(ctx, wholeGate); err != nil {
		return err
	}
	defer gate.Release(wholeGate)
	return f()
}

// Deployment takes the turn of a Deployment that is about to use the Docker
// of App Node n, until done; see share.
func (t *Turns) Deployment(ctx context.Context, n domain.Node, logs io.Writer) (done func(), err error) {
	return t.share(ctx, n.ID, "the App Node "+n.Name, logs)
}

// Build takes the turn of a build on the Build Node n, until done; see
// share.
func (t *Turns) Build(ctx context.Context, n domain.Node, logs io.Writer) (done func(), err error) {
	return t.share(ctx, n.ID, "the Build Node", logs)
}

// errNodeRefreshing refuses Database work on an added App Node while a Node
// refresh of it runs or waits to; DatabaseWork says which Node.
var errNodeRefreshing = fmt.Errorf("%w: a Node refresh is under way", domain.ErrConflict)

// DatabaseWork takes the turn of work on a Database on App Node n, until
// done. It never waits: it returns errNodeRefreshing while a Node refresh of
// n runs or waits to.
func (t *Turns) DatabaseWork(n domain.Node) (done func(), err error) {
	gate := t.gate(n.ID)
	if !gate.TryAcquire(1) {
		return nil, fmt.Errorf("%w: Docker on the App Node %s is being brought up to date; try again once that has ended", errNodeRefreshing, n.Name)
	}
	return func() { gate.Release(1) }, nil
}

// share takes a share of the gate of Node id, what, until done. While other
// work runs there alone, or waits to, it waits, saying so once in logs; it
// returns ctx's error, holding nothing, when ctx ends first.
func (t *Turns) share(ctx context.Context, id, what string, logs io.Writer) (done func(), err error) {
	gate := t.gate(id)
	if !gate.TryAcquire(1) {
		fmt.Fprintf(logs, "==> waiting for %s to be brought up to date\n", what)
		if err := gate.Acquire(ctx, 1); err != nil {
			return nil, err
		}
	}
	return func() { gate.Release(1) }, nil
}

func (t *Turns) gate(id string) *semaphore.Weighted {
	t.mu.Lock()
	defer t.mu.Unlock()
	g, ok := t.gates[id]
	if !ok {
		g = semaphore.NewWeighted(wholeGate)
		t.gates[id] = g
	}
	return g
}

// DeploymentTurns are the turns one Deployment takes, and the time it has
// worked: its time so far, less what it waited for those turns. Waiting is
// queueing, so neither the build time limit nor the "took" line counts it.
type DeploymentTurns struct {
	turns *Turns
	logs  io.Writer
	done  func() // gives back its turn on its App Node; nil before it has one

	mu      sync.Mutex
	worked  time.Duration // as of since
	since   time.Time
	waiting bool // its time worked stands still
	// changed is closed, and replaced, when waiting changes.
	changed chan struct{}
}

// OfDeployment are the turns of a Deployment that starts to work now, and
// says in logs what it waits for. Call Done when its run ends.
func (t *Turns) OfDeployment(logs io.Writer) *DeploymentTurns {
	return &DeploymentTurns{turns: t, logs: logs, since: t.now(), changed: make(chan struct{})}
}

// AppNode takes the Deployment's turn on its App Node n, whose Docker it is
// about to use, until Done; see share. Call it once.
func (d *DeploymentTurns) AppNode(ctx context.Context, n domain.Node) error {
	defer d.wait()()
	done, err := d.turns.share(ctx, n.ID, "the App Node "+n.Name, d.logs)
	d.done = done
	return err
}

// Build takes the turn of the Deployment's build on the Build Node n, until
// done; see share. ready runs first and gets the Build Node ready to build:
// it may wait there for a turn of its own, so it counts as waiting too.
func (d *DeploymentTurns) Build(ctx context.Context, n domain.Node, ready func() error) (done func(), err error) {
	defer d.wait()()
	if err := ready(); err != nil {
		return nil, err
	}
	return d.turns.share(ctx, n.ID, "the Build Node", d.logs)
}

// Done gives back the turn on the App Node, if the Deployment has one.
func (d *DeploymentTurns) Done() {
	if d.done != nil {
		d.done()
	}
}

// Worked is how long the Deployment has worked.
func (d *DeploymentTurns) Worked() time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.workedLocked()
}

// Limit is ctx until the Deployment has worked for limit from now on, which
// ends it with cause passed. Call stop once the limit no longer holds.
func (d *DeploymentTurns) Limit(ctx context.Context, limit time.Duration, passed error) (limited context.Context, stop func()) {
	limited, cancel := context.WithCancelCause(ctx)
	end := d.Worked() + limit
	go func() {
		for {
			d.mu.Lock()
			left, waiting, changed := end-d.workedLocked(), d.waiting, d.changed
			d.mu.Unlock()
			if left <= 0 {
				cancel(passed)
				return
			}
			var out <-chan time.Time // never, while it waits
			if !waiting {
				out = d.turns.after(left)
			}
			select {
			case <-out:
			case <-changed:
			case <-limited.Done():
				return
			}
		}
	}()
	return limited, func() { cancel(nil) }
}

func (d *DeploymentTurns) workedLocked() time.Duration {
	if d.waiting {
		return d.worked
	}
	return d.worked + d.turns.now().Sub(d.since)
}

// wait has the time worked stand still until resume.
func (d *DeploymentTurns) wait() (resume func()) {
	d.setWaiting(true)
	return func() { d.setWaiting(false) }
}

func (d *DeploymentTurns) setWaiting(waiting bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.worked, d.since = d.workedLocked(), d.turns.now()
	d.waiting = waiting
	close(d.changed)
	d.changed = make(chan struct{})
}
