package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"

	"github.com/pantalan/pantalan/internal/domain"
)

// Turns is who may work on the install and on each of its Nodes, and when.
//
// An Upgrade runs alone on the whole install. It starts once no Deployment
// builds or starts and no Backup or restore runs. From when it waits,
// Deployments wait behind it; a Backup or a restore still starts, and is
// waited for too, until the Upgrade runs, which refuses it. An Upgrade
// neither waits for other Database work nor refuses it.
//
// Other work runs alone on its Node: a Node refresh, and putting the Build
// Node's pinned containers back on their pins. It starts once the work
// already there has ended, and until it ends new work on that Node waits (a
// Deployment, a build) or is refused (Database work). A Node's turns are
// first come, first served, so that holds from when the work that runs alone
// starts to wait. Local image deletion takes an exclusive turn without
// waiting, as does deleting an App, including on Pantalan's own Node.
type Turns struct {
	now    func() time.Time
	after  func(time.Duration) <-chan time.Time
	mu     sync.Mutex
	gates  map[string]*semaphore.Weighted // by Node ID; see wholeGate
	images map[string]map[string]int      // active Deployment references by Node

	// work is the work under way that an Upgrade waits for.
	work UpgradeWork
	// startUpgrade starts the Upgrade that waits; nil when none waits.
	startUpgrade func()
	// upgradeStarted is closed, and replaced, when startUpgrade is called.
	upgradeStarted chan struct{}
	// upgradeRuns and upgradeAfter are FollowUpgrades's.
	upgradeRuns  func() bool
	upgradeAfter func(time.Duration) <-chan time.Time
	upgradeWork  func() (func(), error)
}

// wholeGate is the weight of a Node's gate: work that runs alone takes all
// of it, any other work one share.
const wholeGate = math.MaxInt32

// NewTurns measures how long each Deployment works and waits on now, and
// times its build time limit with after.
func NewTurns(now func() time.Time, after func(time.Duration) <-chan time.Time) *Turns {
	return &Turns{
		now:            now,
		after:          after,
		gates:          map[string]*semaphore.Weighted{},
		images:         map[string]map[string]int{},
		upgradeStarted: make(chan struct{}),
		upgradeRuns:    func() bool { return false },
		upgradeAfter:   time.After,
	}
}

// UpgradeWork is the work an Upgrade waits for: the Deployments
// building or starting, and the Backups and restores running.
type UpgradeWork struct {
	Builds, Backups, Restores int
}

// work is a kind of work an Upgrade waits for, counted in UpgradeWork.
type work int

const (
	workBuild work = iota
	workBackup
	workRestore
)

func (w *UpgradeWork) count(k work) *int {
	switch k {
	case workBuild:
		return &w.Builds
	case workBackup:
		return &w.Backups
	}
	return &w.Restores
}

// FollowUpgrades has t ask running whether an Upgrade runs; until it is
// called, none does. Only the root runner knows: an Upgrade outlives the
// Pantalan that asked for it, and can fail and leave Pantalan up. So a
// Deployment it holds asks again every requestPoll, timed by after. running
// is called one call at a time, and must not use t.
func (t *Turns) FollowUpgrades(running func() bool, after func(time.Duration) <-chan time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.upgradeRuns, t.upgradeAfter = running, after
}

// UseUpgradeWorkGate shares this service's work with direct SSH Upgrades.
func (t *Turns) UseUpgradeWorkGate(gate func() (func(), error)) {
	t.upgradeWork = gate
}

// Upgrade has start ask for an Upgrade once no work it waits for is under
// way. It returns start's error when that is at once; an Upgrade that has
// to wait gives it to failed instead. It returns domain.ErrConflict while
// another Upgrade waits or runs. Neither start nor failed may use t.
func (t *Turns) Upgrade(start func() error, failed func(error)) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.upgradeState() != domain.UpgradeIdle {
		return fmt.Errorf("%w: an Upgrade is waiting or running already", domain.ErrConflict)
	}
	if t.work == (UpgradeWork{}) {
		return start()
	}
	t.startUpgrade = func() {
		if err := start(); err != nil {
			failed(err)
		}
	}
	return nil
}

// UpgradeState is where an Upgrade is, and the work under way that one
// waits for.
func (t *Turns) UpgradeState() (domain.UpgradeState, UpgradeWork) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.upgradeState(), t.work
}

// upgradeState is UpgradeState's, with t.mu held.
func (t *Turns) upgradeState() domain.UpgradeState {
	switch {
	case t.startUpgrade != nil:
		return domain.UpgradeWaiting
	case t.upgradeRuns():
		return domain.UpgradeRunning
	}
	return domain.UpgradeIdle
}

// BuildAndStart takes the turn of a Deployment that is about to build, until
// done, once it has started or failed. While an Upgrade waits or runs it
// waits, saying so once in logs; it returns ctx's error, holding nothing,
// when ctx ends first. The wait comes before the Deployment starts to work,
// so before its OfDeployment.
func (t *Turns) BuildAndStart(ctx context.Context, logs io.Writer) (done func(), err error) {
	for said := false; ; said = true {
		t.mu.Lock()
		if t.upgradeState() == domain.UpgradeIdle {
			done, err := t.begin(workBuild)
			if !errors.Is(err, errUpgrading) {
				t.mu.Unlock()
				return done, err
			}
		}
		started, after := t.upgradeStarted, t.upgradeAfter
		t.mu.Unlock()
		if !said {
			fmt.Fprintln(logs, "==> waiting for the Upgrade of Pantalan to end")
		}
		select {
		case <-started: // or it couldn't be asked for
		case <-after(requestPoll):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// begin counts work k as under way until done, which starts a waiting
// Upgrade if k was the last work it waited for. t.mu must be held, and not
// by done's caller.
func (t *Turns) begin(k work) (func(), error) {
	var unlock func()
	if t.upgradeWork != nil {
		var err error
		unlock, err = t.upgradeWork()
		if err != nil {
			return nil, fmt.Errorf("check the Upgrade work lock: %w", err)
		}
		if unlock == nil {
			return nil, errUpgrading
		}
	}
	*t.work.count(k)++
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if unlock != nil {
			unlock()
		}
		*t.work.count(k)--
		if t.startUpgrade == nil || t.work != (UpgradeWork{}) {
			return
		}
		start := t.startUpgrade
		t.startUpgrade = nil
		start()
		close(t.upgradeStarted)
		t.upgradeStarted = make(chan struct{})
	}, nil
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

// tryAlone takes the Node's exclusive turn only if it can start now.
func (t *Turns) tryAlone(id string) (func(), bool) {
	gate := t.gate(id)
	if !gate.TryAcquire(wholeGate) {
		return nil, false
	}
	return func() { gate.Release(wholeGate) }, true
}

// errNodeBusy refuses Database work while exclusive Node work runs or waits.
var errNodeBusy = fmt.Errorf("%w: the Node is busy", domain.ErrConflict)

// DatabaseWork takes the turn of work on a Database on App Node n, until
// done. It never waits: it returns errNodeBusy while exclusive work runs or waits.
func (t *Turns) DatabaseWork(n domain.Node) (done func(), err error) {
	gate := t.gate(n.ID)
	if !gate.TryAcquire(1) {
		return nil, fmt.Errorf("%w: try again when work on the App Node %s finishes", errNodeBusy, n.Name)
	}
	return func() { gate.Release(1) }, nil
}

// errUpgrading refuses a Backup or a restore once an Upgrade runs, since the
// restart would cut it short.
var errUpgrading = fmt.Errorf("%w: an Upgrade of Pantalan is running; wait for it to end", domain.ErrConflict)

// Backup takes the turn of a Backup on App Node n, until done: its Node's, as
// DatabaseWork does, and the Upgrade's. It never waits: it returns
// DatabaseWork's error, or errUpgrading while an Upgrade runs, and holds
// nothing then.
func (t *Turns) Backup(n domain.Node) (done func(), err error) {
	return t.countedDatabaseWork(n, workBackup)
}

// Restore takes the turn of a restore on App Node n, until done, as Backup
// does a Backup's.
func (t *Turns) Restore(n domain.Node) (done func(), err error) {
	return t.countedDatabaseWork(n, workRestore)
}

// countedDatabaseWork is Backup and Restore: DatabaseWork that an Upgrade
// counts as k.
func (t *Turns) countedDatabaseWork(n domain.Node, k work) (done func(), err error) {
	release, err := t.DatabaseWork(n)
	if err != nil {
		return nil, err
	}
	end, err := t.startCountedWork(k)
	if err != nil {
		release()
		return nil, err
	}
	return func() {
		end()
		release()
	}, nil
}

// An upload counts against Upgrade, but needs no exclusive or shared Node work turn.
func (t *Turns) startCountedWork(k work) (func(), error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.upgradeState() == domain.UpgradeRunning {
		return nil, errUpgrading
	}
	return t.begin(k)
}

// share takes a share of the gate of Node id, what, until done. While other
// work runs there alone, or waits to, it waits, saying so once in logs; it
// returns ctx's error, holding nothing, when ctx ends first.
func (t *Turns) share(ctx context.Context, id, what string, logs io.Writer) (done func(), err error) {
	gate := t.gate(id)
	if !gate.TryAcquire(1) {
		fmt.Fprintf(logs, "==> waiting for work on %s to finish\n", what)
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
	turns  *Turns
	logs   io.Writer
	done   func() // gives back its turn on its App Node; nil before it has one
	staged func() // releases the staging image and turn on Pantalan's Node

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
// about to use, until Done or until it needs the Build Node first; see share.
func (d *DeploymentTurns) AppNode(ctx context.Context, n domain.Node) error {
	if d.done != nil {
		return nil
	}
	defer d.wait()()
	done, err := d.turns.share(ctx, n.ID, "the App Node "+n.Name, d.logs)
	d.done = done
	return err
}

// stageLocal holds Pantalan's Node until the destination has received its
// image. Hold the turn through Done so there is no gap after the build.
func (d *DeploymentTurns) stageLocal(ctx context.Context, name, image string) error {
	defer d.wait()()
	release, err := d.turns.share(ctx, domain.FirstNodeID, "the App Node "+name, d.logs)
	if err != nil {
		return err
	}
	unneed := d.turns.needImage(domain.FirstNodeID, image)
	d.staged = func() {
		unneed()
		release()
	}
	return nil
}

// Build takes the Deployment's shared Build Node turn until done. It gives
// back any App Node turn first so a pull always takes Build before AppNode.
// ready, if set, may take its own turn to prepare the Build Node.
func (d *DeploymentTurns) Build(ctx context.Context, n domain.Node, ready func() error) (done func(), err error) {
	d.releaseAppNode()
	defer d.wait()()
	if ready != nil {
		if err := ready(); err != nil {
			return nil, err
		}
	}
	return d.turns.share(ctx, n.ID, "the Build Node", d.logs)
}

// Done releases the staged image, if any, and the Deployment's App Node turn.
func (d *DeploymentTurns) Done() {
	if d.staged != nil {
		d.staged()
	}
	d.releaseAppNode()
}

func (d *DeploymentTurns) releaseAppNode() {
	if d.done != nil {
		d.done()
		d.done = nil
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
