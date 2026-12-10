package docker

import (
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// Against the Docker on this machine, when there is one. Docker clears a
// container's OOMKilled when its restart policy starts it again, so the
// kill is only seen as it happens.
func TestAContainerOverItsMemoryLimitIsReportedAsAnOutOfMemoryKill(t *testing.T) {
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("no Docker to talk to")
	}
	r := New()
	id := domain.NewID()
	name := "pantalan-test-oom-" + id
	t.Cleanup(func() { _ = r.Remove(context.WithoutCancel(t.Context()), name) })

	type kill struct {
		value string
		at    time.Time
	}
	kills := make(chan kill, 16)
	ctx, cancel := context.WithCancel(t.Context())
	watched := make(chan error, 1)
	go func() {
		watched <- r.OutOfMemoryKills(ctx, domain.DatabaseLabel, func(value string, at time.Time) { kills <- kill{value, at} })
	}()
	time.Sleep(time.Second) // docker events reports from when it connects

	before := time.Now()
	// tail buffers a line that never ends, so its memory grows until the
	// kernel kills it; Docker then restarts it.
	if out, err := exec.Command("docker", "run", "-d", "--name", name, "--label", domain.DatabaseLabel+"="+id,
		"--memory", "16m", "--memory-swap", "16m", "--restart", "unless-stopped", "busybox", "tail", "/dev/zero").CombinedOutput(); err != nil {
		t.Fatalf("run a container that outgrows its memory: %v: %s", err, out)
	}

	timeout := time.After(time.Minute)
	for {
		select {
		case k := <-kills:
			if k.value != id {
				continue // another test's Database
			}
			if k.at.Before(before.Add(-time.Second)) || k.at.After(time.Now()) {
				t.Errorf("killed at %v; want between %v and now", k.at, before)
			}
			cancel()
			if err := <-watched; err != nil && ctx.Err() == nil {
				t.Errorf("OutOfMemoryKills = %v after its context ended", err)
			}
			return
		case err := <-watched:
			t.Fatalf("OutOfMemoryKills ended early: %v", err)
		case <-timeout:
			t.Fatal("no out-of-memory kill reported within a minute")
		}
	}
}
