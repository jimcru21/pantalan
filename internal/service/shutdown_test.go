package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// stoppedBuilder is a build cut short by the service stopping: systemd
// signals the whole cgroup, so the docker CLI dies of the same SIGTERM
// that cancels the service's context, and exits 130.
type stoppedBuilder struct{ stop context.CancelFunc }

func (b stoppedBuilder) Build(context.Context, service.BuildRequest) error {
	b.stop()
	return errors.New("docker buildx build --tag pantalan/app:dep --load /var/lib/pantalan/builds/dep: exit status 130")
}

func TestABuildCutShortByShutdownIsRecordedAsInterrupted(t *testing.T) {
	h := newHarness(t)
	app := h.createApp(t, "web")
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	h.builder = stoppedBuilder{stop}
	h.wire()
	dep, err := h.deployer.Start(context.Background(), app.ID, "", false)
	if err != nil {
		t.Fatalf("start: %v", err)
	}

	h.deployer.Run(ctx, dep.ID)

	got := h.get(t, dep.ID)
	if got.Status != domain.DeploymentFailed || got.Error != "interrupted by restart" {
		t.Errorf("deployment = %s %q, want failed %q", got.Status, got.Error, "interrupted by restart")
	}
}
