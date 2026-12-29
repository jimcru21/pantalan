package service_test

import (
	"context"
	"crypto/x509"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/nodelink"
	"github.com/pantalan/pantalan/internal/service"
)

func TestVolumeCaptureRequiresConsentAndRejectsQueuedDeployment(t *testing.T) {
	h := newHarness(t)
	app := h.createApp(t, "capture")
	if _, err := h.deployer.CaptureVolumes(t.Context(), app.ID, service.VolumeCaptureOptions{}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("capture without consent: %v", err)
	}
	if _, err := h.deployer.Start(t.Context(), app.ID, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := h.deployer.BeginAppVolumeOperation(t.Context(), app.ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("acquire App with queued Deployment: %v", err)
	}
}

func TestVolumeCaptureCannotTakeAnAppDownInRecoveryMode(t *testing.T) {
	h := newHarness(t)
	app := h.createApp(t, "capture")
	d := service.NewDeployer(service.DeployerDeps{Recovery: service.NewRecoveryMode(h.store, h.appNodes(), h.serving, nil, "")})
	if _, err := d.CaptureVolumes(t.Context(), app.ID, service.VolumeCaptureOptions{AllowDowntime: true}); !errors.Is(err, service.ErrRecoveryConflict) {
		t.Fatalf("capture in Recovery Mode = %v; want checklist conflict", err)
	}
}

type volumeCaptureFunc func(context.Context, service.VolumeCaptureRequest) (service.VolumeCaptureReply, error)

func (f volumeCaptureFunc) VolumeCapture(ctx context.Context, req service.VolumeCaptureRequest) (service.VolumeCaptureReply, error) {
	return f(ctx, req)
}

func captureLink(t *testing.T, capture service.VolumeCaptureNode) *nodelink.Link {
	t.Helper()
	return testAppNodeLink(t, &nodelink.Agent{VolumeCapturer: capture})
}

func testAppNodeLink(t *testing.T, a *nodelink.Agent) *nodelink.Link {
	t.Helper()
	links := make(chan *nodelink.Link, 1)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if l, err := nodelink.Upgrade(w, r); err == nil {
			links <- l
		}
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(t.Context())
	a.Server, a.Secret = srv.Listener.Addr().String(), "test"
	a.Trusts = func(c *x509.Certificate) bool { return c.Equal(srv.Certificate()) }
	a.ProcRoot, a.Log = t.TempDir(), slog.New(slog.DiscardHandler)
	a.Backoff = func(time.Duration) <-chan time.Time { return nil }
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case link := <-links:
		t.Cleanup(func() { _ = link.Close() })
		return link
	case <-time.After(5 * time.Second):
		t.Fatal("App Node agent did not connect")
		return nil
	}
}

func TestVolumeCaptureRecoversAfterLinkLossOnlyForItsOriginalDeployment(t *testing.T) {
	for _, changed := range []bool{false, true} {
		name := "original"
		if changed {
			name = "changed"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			ctx := t.Context()
			app := h.createApp(t, "capture")
			const node = "capture-node"
			if err := h.store.AddNode(ctx, domain.Node{ID: node, Role: domain.NodeRoleApp, State: domain.NodeReady, Name: node}, "test"); err != nil {
				t.Fatal(err)
			}
			if err := h.store.SetAppNode(ctx, app.ID, node); err != nil {
				t.Fatal(err)
			}
			if err := h.store.AddVolume(ctx, app.ID, domain.Volume{ID: "files", Path: "/data"}); err != nil {
				t.Fatal(err)
			}
			dep := h.seed(t, domain.Deployment{AppID: app.ID, NodeID: node, Status: domain.DeploymentLive, ContainerID: "original"})
			if err := h.store.SetAppRunState(ctx, app.ID, domain.AppRunning, dep.ID); err != nil {
				t.Fatal(err)
			}
			keys := service.NewInstallationBackupKeyService(h.store, h.store)
			if _, err := keys.Generate(ctx, ""); err != nil {
				t.Fatal(err)
			}
			run := make(chan struct{})
			first := captureLink(t, volumeCaptureFunc(func(ctx context.Context, req service.VolumeCaptureRequest) (service.VolumeCaptureReply, error) {
				if req.Action == service.VolumeCaptureRun {
					close(run)
					<-ctx.Done()
					return service.VolumeCaptureReply{}, ctx.Err()
				}
				return service.VolumeCaptureReply{}, nil
			}))
			nodes := service.NewNodeService(h.store, service.NodeAgentVersion{}, nil, nil)
			if err := nodes.Connect(ctx, node, "test", node, "", first); err != nil {
				t.Fatal(err)
			}
			log := slog.New(slog.DiscardHandler)
			notifications := service.NewNotificationService(service.NotificationDeps{Repo: h.store, Now: time.Now, Log: log})
			appNodes := service.NewAppNodes(service.AppNodeDeps{Nodes: nodes, AddedDocker: func(string) (service.NodeDocker, error) {
				return service.NodeDocker{Runtime: h.runtime}, nil
			}})
			deps := service.DeployerDeps{
				Apps: h.store, Deployments: h.store, VolumeCaptures: h.store, VolumeBackupKeys: keys,
				Nodes: nodes, AppNodes: appNodes, Serving: h.serving, Scheduler: h.scheduler,
				Turns: service.NewTurns(time.Now, time.After), Notifications: notifications, Log: log, Projects: h.store,
			}
			d := service.NewDeployer(deps)
			result := make(chan error, 1)
			go func() {
				_, err := d.CaptureVolumes(ctx, app.ID, service.VolumeCaptureOptions{AllowDowntime: true})
				result <- err
			}()
			select {
			case <-run:
				_ = first.Close()
			case err := <-result:
				t.Fatalf("capture did not reach the Node: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("capture did not reach the Node")
			}
			if err := <-result; !errors.Is(err, service.ErrVolumeCaptureRestart) {
				t.Fatalf("lost link while capturing: %v; want pending prior-state recovery", err)
			}
			d = service.NewDeployer(deps) // the new controller must see durable ownership
			if err := d.StartApp(ctx, app.ID); !errors.Is(err, service.ErrAppVolumeOperation) {
				t.Fatalf("power action after restart: %v; want capture conflict", err)
			}
			if changed {
				dep.Status = domain.DeploymentSuperseded
				if err := h.store.SaveDeployment(ctx, dep); err != nil {
					t.Fatal(err)
				}
				h.seed(t, domain.Deployment{AppID: app.ID, NodeID: node, Status: domain.DeploymentLive, ContainerID: "replacement"})
			}
			recovery := make(chan service.VolumeCaptureRequest, 1)
			link := captureLink(t, volumeCaptureFunc(func(_ context.Context, req service.VolumeCaptureRequest) (service.VolumeCaptureReply, error) {
				recovery <- req
				if req.Resume {
					return service.VolumeCaptureReply{PriorState: service.VolumeCaptureRestarted}, nil
				}
				return service.VolumeCaptureReply{PriorState: service.VolumeCaptureUnverified, Problem: "not authorized to resume"}, nil
			}))
			if err := nodes.Connect(ctx, node, "test", node, "", link); err != nil {
				t.Fatal(err)
			}
			// Startup recovery owns the same operation as reconnect recovery.
			if err := d.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case req := <-recovery:
				if req.Action != service.VolumeCaptureFinish || req.ContainerID != "original" || req.Resume == changed {
					t.Fatalf("recovery request = %+v; changed live Deployment %v", req, changed)
				}
			default:
				t.Fatal("no recovery request reached the App Node")
			}
			want := service.VolumeCaptureRestarted
			if changed {
				want = service.VolumeCaptureUnverified
				notices, err := notifications.List(ctx)
				if err != nil || len(notices) == 0 || !strings.Contains(notices[0].Message, "original live Deployment could not be verified") {
					t.Fatalf("notifications = %+v, %v; want original Deployment warning", notices, err)
				}
			}
			if status, err := d.VolumeCaptureStatus(ctx, app.ID); err != nil || status.Pending() || status.PriorState != want {
				t.Fatalf("recovered = %+v, %v; want %s and no exclusion", status, err, want)
			}
		})
	}
}

func TestVolumeCaptureOwnsAppUntilPriorStateIsHandledOnEitherAdapter(t *testing.T) {
	for _, linked := range []bool{false, true} {
		name := "local"
		if linked {
			name = "linked"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			app := h.createApp(t, "capture")
			ctx := t.Context()
			if err := h.store.AddVolume(ctx, app.ID, domain.Volume{ID: "files", Path: "/data"}); err != nil {
				t.Fatal(err)
			}
			nodes := service.NewNodeService(h.store, service.NodeAgentVersion{}, nil, nil)
			node := domain.FirstNodeID
			if linked {
				node = "capture-node"
				if err := h.store.AddNode(ctx, domain.Node{ID: node, Role: domain.NodeRoleApp, State: domain.NodeReady, Name: node}, "test"); err != nil {
					t.Fatal(err)
				}
				if err := h.store.SetAppNode(ctx, app.ID, node); err != nil {
					t.Fatal(err)
				}
			}
			dep := h.seed(t, domain.Deployment{AppID: app.ID, NodeID: node, Status: domain.DeploymentLive, ContainerID: "original", Commit: "original-revision"})
			if err := h.store.SetAppRunState(ctx, app.ID, domain.AppRunning, dep.ID); err != nil {
				t.Fatal(err)
			}
			keys := service.NewInstallationBackupKeyService(h.store, h.store)
			kit, err := keys.Generate(ctx, "")
			if err != nil {
				t.Fatal(err)
			}
			finishing, allowFinish := make(chan struct{}), make(chan struct{})
			capture := volumeCaptureFunc(func(ctx context.Context, req service.VolumeCaptureRequest) (service.VolumeCaptureReply, error) {
				if req.ContainerID != "original" || req.DeploymentID != dep.ID || len(req.Volumes) != 1 || req.Volumes[0].Path != "/data" ||
					!strings.HasPrefix(req.Recipient, "age1") || strings.Contains(req.Recipient, kit.RecoveryKey) {
					return service.VolumeCaptureReply{}, errors.New("wrong original Deployment, Volume set or public recipient")
				}
				if req.Action == service.VolumeCaptureRun && req.Timeout != 3*time.Second {
					return service.VolumeCaptureReply{}, errors.New("wrong capture timeout")
				}
				if req.Action != service.VolumeCaptureFinish {
					return service.VolumeCaptureReply{}, nil
				}
				close(finishing)
				select {
				case <-allowFinish:
				case <-ctx.Done():
					return service.VolumeCaptureReply{}, ctx.Err()
				}
				if !req.Resume {
					return service.VolumeCaptureReply{}, errors.New("did not authorize restarting the original container")
				}
				return service.VolumeCaptureReply{PriorState: service.VolumeCaptureRestarted, Bytes: 4096, CapturedAt: time.Unix(42, 0).UTC()}, nil
			})
			nodeDeps := service.AppNodeDeps{Nodes: nodes, Docker: service.NodeDocker{Runtime: h.runtime}, Router: h.router, Certificates: noCertificates{}}
			if linked {
				link := captureLink(t, capture)
				if err := nodes.Connect(ctx, node, "test", node, "", link); err != nil {
					t.Fatal(err)
				}
			} else {
				nodeDeps.VolumeCapture = capture
			}
			d := service.NewDeployer(service.DeployerDeps{
				Apps: h.store, Deployments: h.store, VolumeCaptures: h.store, VolumeBackupKeys: keys,
				Nodes: nodes, AppNodes: service.NewAppNodes(nodeDeps), Serving: h.serving, Scheduler: h.scheduler, Turns: service.NewTurns(time.Now, time.After),
			})
			type outcome struct {
				status service.VolumeCaptureStatus
				err    error
			}
			result := make(chan outcome, 1)
			go func() {
				status, err := d.CaptureVolumes(ctx, app.ID, service.VolumeCaptureOptions{AllowDowntime: true, Timeout: 3 * time.Second})
				result <- outcome{status, err}
			}()
			select {
			case <-finishing:
			case premature := <-result:
				t.Fatalf("capture did not get to prior-state handling: %+v", premature)
			case <-time.After(5 * time.Second):
				t.Fatal("the App did not reach prior-state handling")
			}
			defer func() {
				select {
				case <-allowFinish:
				default:
					close(allowFinish)
				}
			}()
			if status, err := d.VolumeCaptureStatus(ctx, app.ID); err != nil || status.Phase != service.VolumeCaptureRecovering || status.Bytes != 0 {
				t.Errorf("in-flight status = %+v, %v; want recovering, without a staged artifact", status, err)
			}
			for verb, change := range map[string]func() error{
				"start":    func() error { return d.StartApp(ctx, app.ID) },
				"stop":     func() error { return d.StopApp(ctx, app.ID) },
				"restart":  func() error { return d.RestartApp(ctx, app.ID) },
				"delete":   func() error { return d.DeleteApp(ctx, app.ID) },
				"deploy":   func() error { _, err := d.Start(ctx, app.ID, "", false); return err },
				"rollback": func() error { _, err := d.Redeploy(ctx, app.ID, dep.ID); return err },
				"edit volume": func() error {
					return d.ChangeVolumes(ctx, app.ID, func(domain.App) error { t.Error("Volume was editable"); return nil })
				},
				"capture": func() error {
					_, err := d.CaptureVolumes(ctx, app.ID, service.VolumeCaptureOptions{AllowDowntime: true})
					return err
				},
				"restore": func() error {
					release, err := d.BeginAppVolumeOperation(ctx, app.ID)
					if release != nil {
						release()
					}
					return err
				},
			} {
				if err := change(); !errors.Is(err, service.ErrAppVolumeOperation) {
					t.Errorf("%s during capture: %v; want App Volume operation conflict", verb, err)
				}
			}
			close(allowFinish)
			got := <-result
			if got.err != nil || got.status.NodeID != node || got.status.Phase != service.VolumeCaptureStaged ||
				got.status.PriorState != service.VolumeCaptureRestarted || got.status.Bytes != 4096 {
				t.Fatalf("finished capture = %+v", got)
			}
			queued, err := d.Start(ctx, app.ID, "", false)
			if err != nil || queued.Status != domain.DeploymentQueued {
				t.Fatalf("deploy before upload = %+v, %v; want queued", queued, err)
			}
		})
	}
}
