package service_test

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// The Nodes the tests of Turns work on.
var (
	firstNode = domain.Node{ID: domain.FirstNodeID, Name: "pantalan", Role: domain.NodeRoleApp}
	appNode   = domain.Node{ID: "node-app", Name: "singapore", Role: domain.NodeRoleApp}
	buildNode = domain.Node{ID: "node-build", Name: "builder", Role: domain.NodeRoleBuild}
)

// refresh is work that runs alone on a Node, as a Node refresh does: it
// waits its turn, then runs until end is called.
type refresh struct {
	started bool
	err     error // what Turns returned, once it has ended
	finish  chan error
}

// startRefresh asks for the turn and returns once it runs or waits. Call it,
// and everything else here, in a synctest bubble.
func startRefresh(ctx context.Context, turns *service.Turns, n domain.Node) *refresh {
	r := &refresh{finish: make(chan error, 1)}
	go func() {
		r.err = turns.Alone(ctx, n.ID, func() error {
			r.started = true
			return <-r.finish
		})
	}()
	synctest.Wait()
	return r
}

// end ends the refresh with err, and returns once all it let go on has.
func (r *refresh) end(err error) {
	r.finish <- err
	synctest.Wait()
}

// arrival is a Deployment or a build that asked for its turn.
type arrival struct {
	started bool
	done    func()
	err     error
	logs    strings.Builder
}

// takeTurn asks for a turn on a Node, until done.
type takeTurn func(ctx context.Context, n domain.Node, logs io.Writer) (done func(), err error)

// deploymentTurn takes a Deployment's turn on its App Node.
func deploymentTurn(turns *service.Turns) takeTurn {
	return func(ctx context.Context, n domain.Node, logs io.Writer) (func(), error) {
		d := turns.OfDeployment(logs)
		return d.Done, d.AppNode(ctx, n)
	}
}

// buildTurn takes the turn of a Deployment's build on the Build Node.
func buildTurn(turns *service.Turns) takeTurn {
	return func(ctx context.Context, n domain.Node, logs io.Writer) (func(), error) {
		return turns.OfDeployment(logs).Build(ctx, n, func() error { return nil })
	}
}

// arrive asks for the turn and returns once it has it or waits.
func arrive(ctx context.Context, take takeTurn, n domain.Node) *arrival {
	a := &arrival{}
	go func() {
		a.done, a.err = take(ctx, n, &a.logs)
		a.started = a.err == nil
	}()
	synctest.Wait()
	return a
}

// mustShare takes a share of n for Database work, which must not be refused.
func mustShare(t *testing.T, turns *service.Turns, n domain.Node) (done func()) {
	t.Helper()
	done, err := turns.DatabaseWork(n)
	if err != nil {
		t.Fatalf("Database work on %s was refused: %v", n.Name, err)
	}
	return done
}

func TestDeploymentsAndBuildsWaitForANodeRefresh(t *testing.T) {
	turns := service.NewTurns(time.Now, time.After)
	for _, tc := range []struct {
		name string
		take takeTurn
		node domain.Node
		line string
	}{
		{"a Deployment", deploymentTurn(turns), appNode, "==> waiting for the App Node singapore to be brought up to date\n"},
		{"a build", buildTurn(turns), buildNode, "==> waiting for the Build Node to be brought up to date\n"},
	} {
		t.Run(tc.name+" while one runs", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				running := startRefresh(t.Context(), turns, tc.node)
				a := arrive(t.Context(), tc.take, tc.node)
				if !running.started || a.started {
					t.Fatalf("the Node refresh started: %t, the work beside it: %t; want only the first", running.started, a.started)
				}
				running.end(nil)
				if !a.started {
					t.Fatal("the work still waits after the Node refresh ended")
				}
				if got := a.logs.String(); got != tc.line {
					t.Errorf("logged %q, want %q", got, tc.line)
				}
				a.done()
			})
		})
		t.Run(tc.name+" while one waits", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				first := arrive(t.Context(), tc.take, tc.node)
				waiting := startRefresh(t.Context(), turns, tc.node)
				a := arrive(t.Context(), tc.take, tc.node)
				if !first.started || waiting.started || a.started {
					t.Fatalf("started: the first work %t, the Node refresh %t, the work behind it %t; want only the first", first.started, waiting.started, a.started)
				}
				first.done()
				synctest.Wait()
				if !waiting.started || a.started {
					t.Fatalf("once the first work ended, started: the Node refresh %t, the work behind it %t; want only the first", waiting.started, a.started)
				}
				waiting.end(nil)
				if !a.started {
					t.Fatal("the work still waits after the Node refresh ended")
				}
				if got := first.logs.String(); got != "" {
					t.Errorf("work that didn't wait logged %q", got)
				}
				if got := a.logs.String(); got != tc.line {
					t.Errorf("logged %q, want %q", got, tc.line)
				}
				a.done()
			})
		})
	}
}

func TestDatabaseWorkIsRefusedDuringANodeRefresh(t *testing.T) {
	refused := func(t *testing.T, turns *service.Turns) {
		t.Helper()
		_, err := turns.DatabaseWork(appNode)
		if !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("Database work got %v, want a conflict", err)
		}
		if want := "Docker on the App Node singapore is being brought up to date; try again once that has ended"; !strings.HasSuffix(err.Error(), want) {
			t.Errorf("refused with %q, want it to end %q", err, want)
		}
	}
	synctest.Test(t, func(t *testing.T) {
		turns := service.NewTurns(time.Now, time.After)
		done := mustShare(t, turns, appNode)
		r := startRefresh(t.Context(), turns, appNode)
		if r.started {
			t.Fatal("the Node refresh started beside Database work")
		}
		refused(t, turns) // it waits
		done()
		synctest.Wait()
		if !r.started {
			t.Fatal("the Node refresh still waits after the Database work ended")
		}
		refused(t, turns) // it runs
		r.end(nil)
		mustShare(t, turns, appNode)()
	})
}

func TestANodesTurnsAreFirstComeFirstServed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		turns := service.NewTurns(time.Now, time.After)
		first := arrive(t.Context(), deploymentTurn(turns), appNode)
		one := startRefresh(t.Context(), turns, appNode)
		second := arrive(t.Context(), deploymentTurn(turns), appNode)
		third := arrive(t.Context(), deploymentTurn(turns), appNode)
		two := startRefresh(t.Context(), turns, appNode)
		last := arrive(t.Context(), deploymentTurn(turns), appNode)

		started := func() []bool {
			return []bool{first.started, one.started, second.started, third.started, two.started, last.started}
		}
		for _, step := range []struct {
			name string
			do   func()
			want []bool
		}{
			{"as they arrive", func() {}, []bool{true, false, false, false, false, false}},
			{"the first Deployment ended", first.done, []bool{true, true, false, false, false, false}},
			{"the first Node refresh ended", func() { one.end(nil) }, []bool{true, true, true, true, false, false}},
			{"one of the two Deployments ended", func() { second.done() }, []bool{true, true, true, true, false, false}},
			{"both ended", func() { third.done() }, []bool{true, true, true, true, true, false}},
			{"the second Node refresh ended", func() { two.end(nil) }, []bool{true, true, true, true, true, true}},
		} {
			step.do()
			synctest.Wait()
			if got := started(); !slices.Equal(got, step.want) {
				t.Fatalf("%s: started %v, want %v", step.name, got, step.want)
			}
		}
		last.done()
	})
}

func TestNodesDontHoldEachOtherUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		turns := service.NewTurns(time.Now, time.After)
		app := startRefresh(t.Context(), turns, appNode)
		build := startRefresh(t.Context(), turns, buildNode)
		if !app.started || !build.started {
			t.Fatalf("started: the App Node's refresh %t, the Build Node's %t; want both", app.started, build.started)
		}
		build.end(nil)
		b := arrive(t.Context(), buildTurn(turns), buildNode)
		d := arrive(t.Context(), deploymentTurn(turns), firstNode)
		if !b.started || !d.started {
			t.Fatalf("started: a build on the Build Node %t, a Deployment on Pantalan's own Node %t; want both", b.started, d.started)
		}
		mustShare(t, turns, firstNode)()
		b.done()
		d.done()
		app.end(nil)
	})
}

func TestAFailedNodeRefreshLetsTheWorkWaitingGoOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		turns := service.NewTurns(time.Now, time.After)
		r := startRefresh(t.Context(), turns, appNode)
		d := arrive(t.Context(), deploymentTurn(turns), appNode)
		failed := errors.New("apt-get failed")
		r.end(failed)
		if r.err != failed {
			t.Errorf("the Node refresh returned %v, want %v", r.err, failed)
		}
		if !d.started {
			t.Fatal("the Deployment still waits after the Node refresh failed")
		}
		d.done()
	})
}

func TestWorkCancelledWhileItWaitsHoldsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		turns := service.NewTurns(time.Now, time.After)
		r := startRefresh(t.Context(), turns, appNode)
		ctx, cancel := context.WithCancel(t.Context())
		d := arrive(ctx, deploymentTurn(turns), appNode)
		cancel()
		synctest.Wait()
		if !errors.Is(d.err, context.Canceled) {
			t.Fatalf("a cancelled Deployment got %v, want the context's error", d.err)
		}
		r.end(nil)
		next := startRefresh(t.Context(), turns, appNode)
		if !next.started {
			t.Fatal("a Node refresh waits for the cancelled Deployment")
		}
		next.end(nil)
	})
}

func TestANodeRefreshCancelledWhileItWaitsHoldsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		turns := service.NewTurns(time.Now, time.After)
		first := arrive(t.Context(), deploymentTurn(turns), appNode)
		ctx, cancel := context.WithCancel(t.Context())
		r := startRefresh(ctx, turns, appNode)
		behind := arrive(t.Context(), deploymentTurn(turns), appNode)
		cancel()
		synctest.Wait()
		if r.started || !errors.Is(r.err, context.Canceled) {
			t.Fatalf("a cancelled Node refresh ran: %t, and got %v; want the context's error alone", r.started, r.err)
		}
		if !behind.started {
			t.Fatal("the Deployment behind it still waits")
		}
		first.done()
		behind.done()
	})
}

func TestTheTimeADeploymentWaitsForATurnIsntTimeItWorked(t *testing.T) {
	for _, tc := range []struct {
		name string
		node domain.Node
		take func(context.Context, *service.Turns, *service.DeploymentTurns) error
	}{
		{"on its App Node", appNode, func(ctx context.Context, _ *service.Turns, d *service.DeploymentTurns) error {
			return d.AppNode(ctx, appNode)
		}},
		{"for its build on the Build Node", buildNode, func(ctx context.Context, _ *service.Turns, d *service.DeploymentTurns) error {
			done, err := d.Build(ctx, buildNode, func() error { return nil })
			if err == nil {
				done()
			}
			return err
		}},
		{"to get the Build Node ready for its build", buildNode, func(ctx context.Context, turns *service.Turns, d *service.DeploymentTurns) error {
			done, err := d.Build(ctx, buildNode, func() error {
				return turns.Alone(ctx, buildNode.ID, func() error { return nil })
			})
			if err == nil {
				done()
			}
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				turns := service.NewTurns(time.Now, time.After)
				r := startRefresh(t.Context(), turns, tc.node)
				d := turns.OfDeployment(io.Discard)
				defer d.Done()
				worked := func(when string, want time.Duration) {
					t.Helper()
					if got := d.Worked(); got != want {
						t.Errorf("%s it had worked %s, want %s", when, got, want)
					}
				}
				time.Sleep(2 * time.Second)
				worked("before the wait", 2*time.Second)
				taken := make(chan error, 1)
				go func() { taken <- tc.take(t.Context(), turns, d) }()
				time.Sleep(time.Hour)
				worked("during the wait", 2*time.Second)
				r.end(nil)
				if err := <-taken; err != nil {
					t.Fatal(err)
				}
				time.Sleep(3 * time.Second)
				worked("after the wait", 5*time.Second)
			})
		})
	}
}

func TestTheBuildTimeLimitCountsOnlyTheTimeTheDeploymentWorked(t *testing.T) {
	passed := errors.New("the limit passed")
	synctest.Test(t, func(t *testing.T) {
		turns := service.NewTurns(time.Now, time.After)
		r := startRefresh(t.Context(), turns, appNode)
		d := turns.OfDeployment(io.Discard)
		defer d.Done()
		time.Sleep(time.Minute) // before the limit is set: not counted
		ctx, stop := d.Limit(t.Context(), 10*time.Second, passed)
		defer stop()
		mustRun := func(when string) {
			t.Helper()
			synctest.Wait()
			if ctx.Err() != nil {
				t.Fatalf("%s the limit has passed, want it not to", when)
			}
		}

		time.Sleep(4 * time.Second)
		taken := make(chan error, 1)
		go func() { taken <- d.AppNode(ctx, appNode) }()
		time.Sleep(time.Hour)
		mustRun("during the wait")
		r.end(nil)
		if err := <-taken; err != nil {
			t.Fatal(err)
		}
		time.Sleep(6*time.Second - 1)
		mustRun("just before 10s of work")
		time.Sleep(1)
		synctest.Wait()
		if got := context.Cause(ctx); got != passed {
			t.Errorf("after 10s of work the context's cause is %v, want %v", got, passed)
		}
	})
}

func TestAStoppedBuildTimeLimitNeverPasses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := service.NewTurns(time.Now, time.After).OfDeployment(io.Discard)
		ctx, stop := d.Limit(t.Context(), time.Second, errors.New("the limit passed"))
		stop()
		time.Sleep(time.Minute)
		if got := context.Cause(ctx); got != context.Canceled {
			t.Errorf("the stopped limit's cause is %v, want %v", got, context.Canceled)
		}
	})
}
