package service_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodelink"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/volumebackup"
)

type volumeSetNodeFunc func(context.Context, service.VolumeSetRequest, service.VolumeRestoreArchive) (service.VolumeSetReply, error)

func (f volumeSetNodeFunc) VolumeSet(ctx context.Context, req service.VolumeSetRequest, archive service.VolumeRestoreArchive) (service.VolumeSetReply, error) {
	return f(ctx, req, archive)
}

func TestRestoreAndRollbackLeaveAppStopped(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	app := h.createApp(t, "web")
	if err := h.store.AddVolume(ctx, app.ID, domain.Volume{ID: "volume-1", Path: "/data"}); err != nil {
		t.Fatal(err)
	}
	dep, err := h.deploy(app.ID)
	if err != nil {
		t.Fatal(err)
	}
	f := newRestoreFixture(t)
	f.artifact, f.request.Trust = restoreArtifact(t, app.ID, "/data")
	f.app, err = h.store.GetApp(ctx, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.deploys.Live = &dep
	f.target.Running, f.target.ContainerPresent = true, true
	f.target.Mounts = []service.Mount{{Volume: "pantalan-" + app.ID + "-volume-volume-1", Path: "/data"}}
	prepared, err := f.prepare()
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Close()
	events := &volumeSetScenario{h: h, app: app, dep: dep, active: "before"}
	d := restoreDeployer(h, volumeSetNodeFunc(events.node))
	stageFailed := errors.New("staging interrupted")
	interrupted := restoreDeployer(h, volumeSetNodeFunc(func(ctx context.Context, req service.VolumeSetRequest, archive service.VolumeRestoreArchive) (service.VolumeSetReply, error) {
		if req.Action == service.VolumeSetStage {
			return service.VolumeSetReply{}, stageFailed
		}
		return events.node(ctx, req, archive)
	}))
	discarded, err := f.prepare()
	if err != nil {
		t.Fatal(err)
	}
	defer discarded.Close()
	if _, err := interrupted.RestoreVolumes(ctx, discarded, discarded.Preview().Confirmation); !errors.Is(err, stageFailed) {
		t.Fatalf("interrupted restore: %v", err)
	}
	if err := d.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if got := h.router.routes[app.Name+".example.test"]; got != "" {
		t.Fatalf("ordinary restart published the original route after a failed first restore: %q", got)
	}
	if err := d.StartApp(ctx, app.ID); err != nil {
		t.Fatal(err)
	}
	cfg := domain.VolumeBackupScheduleConfig{Enabled: true, TimeUTC: "04:00"}
	if _, err := d.SetVolumeBackupSchedule(ctx, app.ID, cfg, true); err != nil {
		t.Fatal(err)
	}
	scheduleAwaitingStart := func(d *service.Deployer, want bool) {
		t.Helper()
		view, err := d.VolumeBackupSchedule(ctx, app.ID)
		if err != nil || strings.Contains(view.BlockedReason, "return the restored App to service") != want {
			t.Fatalf("schedule awaiting explicit start = %+v, %v; want %v", view, err, want)
		}
	}
	if _, err := d.RestoreVolumes(ctx, prepared, "not-the-preview"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("unconfirmed restore: %v", err)
	}
	status, err := d.RestoreVolumes(ctx, prepared, prepared.Preview().Confirmation)
	if err != nil {
		t.Fatal(err)
	}
	if events.active != "hello" || events.retained != "before" || status.Phase != service.VolumeSetRetained || !status.Restored {
		t.Fatalf("restore = active %q retained %q, %+v", events.active, events.retained, status)
	}
	d = restoreDeployer(h, volumeSetNodeFunc(events.node))
	scheduleAwaitingStart(d, true)
	if err := d.DeleteApp(ctx, app.ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("deleting App with retained set: %v", err)
	}
	if err := d.StartApp(ctx, app.ID); err != nil {
		t.Fatal(err)
	}
	if got := h.router.routes[app.Name+".example.test"]; got == "" {
		t.Fatal("explicit startup did not restore public traffic")
	}
	scheduleAwaitingStart(d, false)
	if err := d.StopApp(ctx, app.ID); err != nil {
		t.Fatal(err)
	}
	scheduleAwaitingStart(d, false) // an ordinary stop does not re-arm the restore hold
	events.active = "new writes"
	if _, err := d.RollbackVolumes(ctx, app.ID, status.ID, false); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("rollback without destructive confirmation: %v", err)
	}
	status, err = d.RollbackVolumes(ctx, app.ID, status.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if events.active != "before" || events.retained != "new writes" || status.Restored {
		t.Fatalf("rollback = active %q retained %q, %+v", events.active, events.retained, status)
	}
	state, err := d.VolumeSetStatus(ctx, app.ID)
	if err != nil || state.RetainedBytes != int64(len("new writes")) {
		t.Fatalf("retained usage: %+v, %v", state, err)
	}
	if err := d.DiscardRetainedVolumes(ctx, app.ID, status.ID, true); err != nil {
		t.Fatal(err)
	}
	if events.active != "before" || events.retained != "" {
		t.Fatalf("discard affected the selected set: %q, %q", events.active, events.retained)
	}
	d = restoreDeployer(h, volumeSetNodeFunc(events.node))
	if err := d.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	scheduleAwaitingStart(d, true) // discarding retained data does not authorize service
	if got := h.router.routes[app.Name+".example.test"]; got != "" {
		t.Fatalf("a restart after discard republished stopped App traffic: %q", got)
	}
	dep, err = h.deploy(app.ID)
	if err != nil {
		t.Fatal(err)
	}
	mounts := h.runtime.containers[dep.ContainerID].mounts
	if len(mounts) != 1 || mounts[0] != (service.Mount{Volume: "pantalan-" + app.ID + "-volume-volume-1", Path: "/data", NoCopy: true}) {
		t.Fatalf("subsequent Deployment didn't mount the selected data: %+v", mounts)
	}
}

func TestVolumeRestoreAddedNodeDisconnectRequiresReconciliation(t *testing.T) {
	for _, interruptedAt := range []service.VolumeSetAction{service.VolumeSetStage, service.VolumeSetSwitch} {
		t.Run(string(interruptedAt), func(t *testing.T) {
			h := newHarness(t)
			ctx := t.Context()
			app := h.createApp(t, "web")
			const node = "restore-node"
			for _, err := range []error{
				h.store.AddNode(ctx, domain.Node{ID: node, Role: domain.NodeRoleApp, State: domain.NodeReady, Name: node}, "test"),
				h.store.SetAppNode(ctx, app.ID, node),
				h.store.AddVolume(ctx, app.ID, domain.Volume{ID: "volume-1", Path: "/data"}),
			} {
				if err != nil {
					t.Fatal(err)
				}
			}
			f := newRestoreFixture(t)
			f.artifact, f.request.Trust = restoreArtifact(t, app.ID, "/data")
			var err error
			f.app, err = h.store.GetApp(ctx, app.ID)
			if err != nil {
				t.Fatal(err)
			}
			f.deploys.Live = nil
			prepared, err := f.prepare()
			if err != nil {
				t.Fatal(err)
			}
			defer prepared.Close()

			turns := service.NewTurns(time.Now, time.After)
			nodes := service.NewNodeService(h.store, service.NodeAgentVersion{}, nil, turns)
			appNodes := service.NewAppNodes(service.AppNodeDeps{Nodes: nodes})
			log := slog.New(slog.DiscardHandler)
			boot := func() *service.Deployer {
				serving := service.NewServing(service.ServingDeps{Apps: h.store, Deployments: h.store, AppNodes: appNodes, Log: log})
				return service.NewDeployer(service.DeployerDeps{
					Apps: h.store, Deployments: h.store, VolumeSets: h.store, VolumeBackupSchedules: h.store,
					AppNodes: appNodes, Nodes: nodes, Turns: turns, Serving: serving, Scheduler: h.scheduler, Log: log,
				})
			}
			received := make(chan service.VolumeSetRequest, 1)
			dir := t.TempDir()
			link := testAppNodeLink(t, &nodelink.Agent{Proxy: &fakeRouter{routes: map[string]string{}}, VolumeSets: func(call context.Context, req service.VolumeSetRequest, stream io.Reader) (service.VolumeSetReply, error) {
				if req.Action == service.VolumeSetStage {
					staged, err := volumebackup.ExtractArchive(call, stream, []volumebackup.Volume{{ID: "volume-1", MountPath: "/data"}}, dir)
					if err != nil {
						return service.VolumeSetReply{}, err
					}
					content, err := os.ReadFile(filepath.Join(staged, "volume-1", "message"))
					if err != nil || string(content) != "hello" {
						return service.VolumeSetReply{}, fmt.Errorf("wrong archive data %q: %v", content, err)
					}
				}
				if req.Action == interruptedAt {
					received <- req
					<-call.Done()
					return service.VolumeSetReply{}, call.Err()
				}
				return service.VolumeSetReply{Restored: req.Restored}, nil
			}})
			if err := nodes.Connect(ctx, node, "test", node, "", link); err != nil {
				t.Fatal(err)
			}
			d := boot()
			type result struct {
				state service.VolumeSetStatus
				err   error
			}
			done := make(chan result, 1)
			go func() {
				state, err := d.RestoreVolumes(ctx, prepared, prepared.Preview().Confirmation)
				done <- result{state, err}
			}()
			select {
			case <-received:
				_ = link.Close()
			case got := <-done:
				t.Fatalf("restore did not reach %s: %v", interruptedAt, got.err)
			case <-time.After(5 * time.Second):
				t.Fatalf("restore did not reach %s", interruptedAt)
			}
			lost := <-done
			if !errors.Is(lost.err, service.ErrVolumeSetReconcile) || !lost.state.Pending() {
				t.Fatalf("lost response was not reconciliable: %+v", lost)
			}
			// Start a fresh controller on the durable checkpoint. Boot cannot
			// resume an operation (the first Node link has gone).
			d = boot()
			if err := d.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			if err := d.StartApp(ctx, app.ID); !errors.Is(err, service.ErrVolumeSetReconcile) {
				t.Fatalf("interrupted restore admitted startup: %v", err)
			}
			if err := d.DeleteApp(ctx, app.ID); !errors.Is(err, service.ErrVolumeSetReconcile) {
				t.Fatalf("interrupted restore admitted deletion: %v", err)
			}
			cfg := domain.VolumeBackupScheduleConfig{Enabled: true, TimeUTC: "04:00"}
			view, err := d.SetVolumeBackupSchedule(ctx, app.ID, cfg, true)
			if err != nil || !strings.Contains(view.BlockedReason, "unfinished Volume Restore") {
				t.Fatalf("interrupted restore did not visibly suspend the schedule: %+v, %v", view, err)
			}

			reconnected := testAppNodeLink(t, &nodelink.Agent{Proxy: &fakeRouter{routes: map[string]string{}}, VolumeSets: func(_ context.Context, req service.VolumeSetRequest, _ io.Reader) (service.VolumeSetReply, error) {
				switch req.Action {
				case service.VolumeSetStop, service.VolumeSetDiscard:
					return service.VolumeSetReply{}, nil
				case service.VolumeSetReconcile:
					// The switch completed on the Node but its acknowledgement was lost.
					return service.VolumeSetReply{Restored: true, RetainedBytes: 4096}, nil
				default:
					return service.VolumeSetReply{}, fmt.Errorf("recovery attempted to resume the restore: %s", req.Action)
				}
			}})
			if err := nodes.Connect(ctx, node, "test", node, "", reconnected); err != nil {
				t.Fatal(err)
			}
			state, err := d.ReconcileVolumeRestore(ctx, app.ID, lost.state.ID)
			if err != nil {
				t.Fatal(err)
			}
			if interruptedAt == service.VolumeSetStage && state.ID != "" || interruptedAt == service.VolumeSetSwitch && (state.Phase != service.VolumeSetRetained || !state.Restored) {
				t.Fatalf("wrong reconciliation result after %s: %+v", interruptedAt, state)
			}
			app, err = h.store.GetApp(ctx, app.ID)
			if err != nil || app.RunState != domain.AppStopped {
				t.Fatalf("App not left stopped: %v, %v", app.RunState, err)
			}
		})
	}
}

func TestReplacementRestoreDoesNotNeedSourceAndStaysBlockedOnRestart(t *testing.T) {
	for _, outcome := range []string{"aborted", "switched"} {
		t.Run(outcome, func(t *testing.T) {
			h := newHarness(t)
			ctx := t.Context()
			app := h.createApp(t, "web")
			const source = "lost-node"
			for _, err := range []error{
				h.store.AddNode(ctx, domain.Node{ID: source, Role: domain.NodeRoleApp, State: domain.NodeReady, Name: source}, "test"),
				h.store.AddNode(ctx, domain.Node{ID: "builder", Role: domain.NodeRoleBuild, State: domain.NodeReady, Name: "builder"}, "builder-secret"),
				h.store.AddNode(ctx, domain.Node{ID: "offline", Role: domain.NodeRoleApp, State: domain.NodeReady, Name: "offline"}, "offline-secret"),
				h.store.SetAppNode(ctx, app.ID, source),
				h.store.AddVolume(ctx, app.ID, domain.Volume{ID: "volume-1", Path: "/data"}),
			} {
				if err != nil {
					t.Fatal(err)
				}
			}
			f := newRestoreFixture(t)
			f.artifact, f.request.Trust = restoreArtifact(t, app.ID, "/data")
			f.request.ReplacementNodeID = domain.FirstNodeID
			turns := service.NewTurns(time.Now, time.After)
			nodes := service.NewNodeService(h.store, service.NodeAgentVersion{}, nil, turns)
			dirty := false
			node := volumeSetNodeFunc(func(_ context.Context, req service.VolumeSetRequest, _ service.VolumeRestoreArchive) (service.VolumeSetReply, error) {
				if req.ContainerID != "" || !req.CleanTarget && req.Action == service.VolumeSetCheck {
					t.Fatalf("replacement received unsafe request: %+v", req)
				}
				switch req.Action {
				case service.VolumeSetCheck:
					if dirty {
						return service.VolumeSetReply{Problem: "the replacement Volume is not empty"}, nil
					}
				case service.VolumeSetSwitch:
					return service.VolumeSetReply{}, errors.New("replacement disconnected during switch")
				case service.VolumeSetReconcile:
					return service.VolumeSetReply{Restored: outcome == "switched"}, nil
				}
				return service.VolumeSetReply{Restored: req.Restored}, nil
			})
			appNodes := service.NewAppNodes(service.AppNodeDeps{
				Nodes: nodes, VolumeSets: node, Router: h.router,
				Docker: service.NodeDocker{Runtime: h.runtime, RestoreSpace: func(context.Context) (service.VolumeRestoreSpace, error) {
					return f.target.Space, nil
				}},
			})
			prepare := service.NewVolumeRestorePreparer(service.VolumeRestoreDeps{
				Store: h.store, Download: f.download, Verify: verifyVolumeRestoreFixture,
				Inspect: appNodes.InspectVolumeRestore, ReplacementNodes: appNodes, ScratchDir: f.scratch,
			})
			f.request.ReadCredentials = &service.VolumeRestoreCredentials{AccessKey: "restore", SecretKey: "restore"}
			if _, err := prepare.Prepare(ctx, app.ID, f.request); !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("disconnected source without a fence = %v", err)
			}
			f.request.FencedSourceNodeID = source
			for _, target := range []string{source, "builder", "offline", "unregistered"} {
				bad := f.request
				bad.ReplacementNodeID = target
				if _, err := prepare.Prepare(ctx, app.ID, bad); !errors.Is(err, domain.ErrInvalid) {
					t.Fatalf("unsafe target %s = %v", target, err)
				}
			}
			p, err := prepare.Prepare(ctx, app.ID, f.request)
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			if view := p.Preview(); view.Target.NodeID != domain.FirstNodeID || view.SourceNodeID != source || view.DowntimeRequired {
				t.Fatalf("replacement preview = %+v", view)
			}
			boot := func() *service.Deployer {
				log := slog.New(slog.DiscardHandler)
				serving := service.NewServing(service.ServingDeps{Apps: h.store, Deployments: h.store, AppNodes: appNodes, Log: log})
				return service.NewDeployer(service.DeployerDeps{
					Apps: h.store, Deployments: h.store, VolumeSets: h.store, AppNodes: appNodes,
					Nodes: nodes, Turns: turns, Serving: serving, Scheduler: h.scheduler, Log: log,
				})
			}
			d := boot()
			if _, err := d.MoveApp(ctx, app.ID, domain.FirstNodeID); !errors.Is(err, domain.ErrConflict) {
				t.Fatalf("ordinary move with Volumes = %v", err)
			}
			dirty = true
			if _, err := d.RestoreVolumes(ctx, p, p.Preview().Confirmation); !errors.Is(err, domain.ErrConflict) {
				t.Fatalf("replacement became nonempty after preview: %v", err)
			}
			dirty = false
			p, err = prepare.Prepare(ctx, app.ID, f.request)
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			status, err := d.RestoreVolumes(ctx, p, p.Preview().Confirmation)
			if !errors.Is(err, service.ErrVolumeSetReconcile) || !status.Pending() {
				t.Fatalf("interrupted replacement = %+v, %v", status, err)
			}
			d = boot()
			if err := d.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Start(ctx, app.ID, "", false); !errors.Is(err, service.ErrVolumeSetReconcile) {
				t.Fatalf("restart admitted deployment after interrupted switch: %v", err)
			}
			if got, err := h.store.GetApp(ctx, app.ID); err != nil || got.NodeID != source || got.RunState != domain.AppStopped {
				t.Fatalf("restart changed interrupted assignment: %+v, %v", got, err)
			}
			resolved, err := d.ReconcileVolumeRestore(ctx, app.ID, status.ID)
			if err != nil {
				t.Fatal(err)
			}
			if outcome == "switched" {
				got, err := h.store.GetApp(ctx, app.ID)
				if err != nil || got.NodeID != domain.FirstNodeID || !resolved.Restored || got.RunState != domain.AppStopped {
					t.Fatalf("lost acknowledgement did not reconcile the replacement, stopped: %+v, %+v, %v", got, resolved, err)
				}
				if _, err := d.StartFromPush(ctx, app.ID, "main"); !errors.Is(err, service.ErrVolumeRestoreNeedsDeployment) {
					t.Fatalf("reconciling authorized an unattended Deployment: %v", err)
				}
			} else if _, err := d.Start(ctx, app.ID, "", false); !errors.Is(err, service.ErrVolumeSourceFenced) {
				t.Fatalf("reconciling an aborted restore authorized the fenced source: %v", err)
			}
		})
	}
}

type volumeSetScenario struct {
	h                *harness
	app              domain.App
	dep              domain.Deployment
	active, retained string
}

func (s *volumeSetScenario) node(ctx context.Context, req service.VolumeSetRequest, archive service.VolumeRestoreArchive) (service.VolumeSetReply, error) {
	switch req.Action {
	case service.VolumeSetCheck:
	case service.VolumeSetStop:
		if s.h.router.routes[s.app.Name+".example.test"] != "" {
			return service.VolumeSetReply{}, errors.New("public route still present when stopping")
		}
		if err := s.h.runtime.Stop(ctx, s.dep.ContainerID); err != nil {
			return service.VolumeSetReply{}, err
		}
	case service.VolumeSetReserve:
	case service.VolumeSetStage:
		dir, err := archive.Extract(ctx, s.h.dataDir)
		if err != nil {
			return service.VolumeSetReply{}, err
		}
		defer os.RemoveAll(dir)
		content, err := os.ReadFile(filepath.Join(dir, "volume-1", "message"))
		if err != nil {
			return service.VolumeSetReply{}, err
		}
		s.retained = string(content)
	case service.VolumeSetSwitch:
		app, err := s.h.store.GetApp(ctx, s.app.ID)
		if err != nil {
			return service.VolumeSetReply{}, err
		}
		if app.RunState != domain.AppStopped {
			return service.VolumeSetReply{}, errors.New("App was not marked stopped before switching")
		}
		s.active, s.retained = s.retained, s.active
	case service.VolumeSetDiscard:
		s.retained = ""
	default:
		if req.Action != service.VolumeSetMeasure {
			return service.VolumeSetReply{}, errors.New("unexpected App Node command")
		}
	}
	return service.VolumeSetReply{Restored: req.Restored, RetainedBytes: int64(len(s.retained))}, nil
}

func restoreDeployer(h *harness, adapter service.VolumeSetNode) *service.Deployer {
	turns := service.NewTurns(time.Now, time.After)
	nodes := service.NewNodeService(h.store, service.NodeAgentVersion{}, nil, turns)
	appNodes := service.NewAppNodes(service.AppNodeDeps{Nodes: nodes, VolumeSets: adapter, Docker: service.NodeDocker{Runtime: h.runtime}, Router: h.router})
	return service.NewDeployer(service.DeployerDeps{
		Apps: h.store, Deployments: h.store, VolumeSets: h.store, AppNodes: appNodes, VolumeBackupSchedules: h.store,
		Turns: turns, Nodes: nodes, Serving: h.serving, Runtime: h.runtime, Scheduler: h.scheduler, DataDir: h.dataDir, Log: slog.New(slog.DiscardHandler),
	})
}
