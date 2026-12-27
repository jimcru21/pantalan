package service_test

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// createAppOn creates an App listening on port (0: detect) with env vars.
func (h *harness) createAppOn(t *testing.T, name string, port int, env map[string]string) domain.App {
	t.Helper()
	app := h.createApp(t, name)
	app, err := h.apps.Update(context.Background(), app.ID, domain.App{
		ProjectID: app.ProjectID, Name: app.Name, RepoURL: app.RepoURL, Port: port,
	}, false, nil, service.HTTPHealthCheckUpdate{})
	if err != nil {
		t.Fatalf("set port: %v", err)
	}
	if err := h.apps.SetEnv(context.Background(), app.ID, env); err != nil {
		t.Fatalf("set env: %v", err)
	}
	return app
}

func TestADeploymentUsesThePortItDetects(t *testing.T) {
	for _, tc := range []struct {
		name     string
		port     int
		env      map[string]string
		exposed  []int
		want     int
		wantPORT string
	}{
		{"the App's port first", 4000, map[string]string{"PORT": "5000"}, []int{8080}, 4000, "5000"},
		{"the App's port, given to the container as PORT", 4000, nil, []int{8080}, 4000, "4000"},
		{"else the App's PORT env var", 0, map[string]string{"PORT": "5000"}, []int{8080}, 5000, "5000"},
		{"else the image's single exposed port", 0, nil, []int{8080}, 8080, "8080"},
		{"else 3000", 0, nil, nil, 3000, "3000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.runtime.exposed = tc.exposed
			app := h.createAppOn(t, "web", tc.port, tc.env)

			dep, err := h.deploy(app.ID)
			if err != nil {
				t.Fatalf("deploy: %v", err)
			}
			if dep.Port != tc.want {
				t.Errorf("Deployment port = %d, want %d", dep.Port, tc.want)
			}
			ctr := h.runtime.containers[dep.ContainerID]
			if ctr.port != tc.want {
				t.Errorf("container port = %d, want %d", ctr.port, tc.want)
			}
			if got := ctr.env["PORT"]; got != tc.wantPORT {
				t.Errorf("container PORT = %q, want %q", got, tc.wantPORT)
			}
		})
	}
}

func TestAnImageExposingSeveralPortsFailsTheDeploymentAskingForTheAppsPort(t *testing.T) {
	h := newHarness(t)
	h.runtime.exposed = []int{80, 443}
	app := h.createAppOn(t, "web", 0, nil)

	dep, err := h.deploy(app.ID)
	if err == nil {
		t.Fatal("deploy succeeded, want it to fail")
	}
	if dep.Status != domain.DeploymentFailed || !strings.Contains(dep.Error, "set the App's port") {
		t.Errorf("Deployment = %s %q, want failed asking to set the App's port", dep.Status, dep.Error)
	}
	if h.runtime.started != 0 {
		t.Errorf("%d containers started, want none", h.runtime.started)
	}
}

func TestAFailedHealthCheckNamesThePortItTried(t *testing.T) {
	h := newHarness(t)
	h.runtime.exposed = []int{8080}
	h.health.unhealthy["127.0.0.1:9001"] = true
	app := h.createAppOn(t, "web", 0, nil)

	dep, _ := h.deploy(app.ID)
	if !strings.Contains(dep.Error, "port 8080") {
		t.Errorf("error = %q, want it to name port 8080", dep.Error)
	}
}

func TestTheAppsEnvVarsAreNotChangedByGivingTheContainerPORT(t *testing.T) {
	h := newHarness(t)
	app := h.createAppOn(t, "web", 4000, map[string]string{"GREETING": "hi"})

	if _, err := h.deploy(app.ID); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	got, err := h.store.GetApp(context.Background(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if names := slices.Sorted(maps.Keys(got.Env)); !slices.Equal(names, []string{"GREETING"}) {
		t.Errorf("App env = %v, want only GREETING", names)
	}
}

func TestRecoveryLooksUpTheContainerOnThePortItsDeploymentUsed(t *testing.T) {
	h := newHarness(t)
	h.runtime.exposed = []int{8080}
	app := h.createAppOn(t, "web", 0, nil)
	dep, err := h.deploy(app.ID)
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	ctr := h.runtime.containers[dep.ContainerID]
	ctr.upstream = "127.0.0.1:9500" // Docker restarted it on a new port
	h.runtime.containers[dep.ContainerID] = ctr

	h.restart(t)

	if got := h.router.routes[app.Name+".example.test"]; got != "127.0.0.1:9500" {
		t.Errorf("route = %q, want the container's new upstream 127.0.0.1:9500", got)
	}
}
