package service

import (
	"context"
	"fmt"
	"io"
	"math"
	"sync"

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
	mu    sync.Mutex
	gates map[string]*semaphore.Weighted // by Node ID; see wholeGate
}

// wholeGate is the weight of a Node's gate: work that runs alone takes all
// of it, any other work one share.
const wholeGate = math.MaxInt32

func NewTurns() *Turns {
	return &Turns{gates: map[string]*semaphore.Weighted{}}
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
