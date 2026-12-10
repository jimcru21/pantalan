package docker

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// Against the Docker on this machine, when there is one.
func TestVolumeSizeIsWhatTheVolumeHolds(t *testing.T) {
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("no Docker to talk to")
	}
	r := New()
	volume := "pantalan-test-" + domain.NewID()
	t.Cleanup(func() { _ = r.RemoveVolume(context.WithoutCancel(t.Context()), volume) })
	if out, err := exec.Command("docker", "run", "--rm", "--mount", "type=volume,source="+volume+",target=/v", "busybox",
		"dd", "if=/dev/zero", "of=/v/data", "bs=1000000", "count=3").CombinedOutput(); err != nil {
		t.Fatalf("write 3 MB to the volume: %v: %s", err, out)
	}

	// Docker gives four significant digits.
	if size, err := r.VolumeSize(t.Context(), volume); err != nil || size < 2_990_000 || size > 3_100_000 {
		t.Errorf("VolumeSize = %d, %v; want about 3 MB", size, err)
	}
	if size, err := r.VolumeSize(t.Context(), volume+"-none"); err != nil || size != 0 {
		t.Errorf("VolumeSize of no volume = %d, %v; want 0", size, err)
	}
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{"0B": 0, "512B": 512, "3.656kB": 3656, "412.5MB": 412_500_000, "1.25GB": 1_250_000_000, "N/A": 0} {
		if got := parseSize(in); got != want {
			t.Errorf("parseSize(%q) = %d, want %d", in, got, want)
		}
	}
}

// An App's Volume, against the Docker on this machine when there is one:
// empty, it starts with the image's files at its path; the container a
// Deployment starts shares it with the live one while they swap; and the
// files outlive both.
func TestAnAppsVolumeStartsWithTheImagesFilesAndOutlivesItsContainers(t *testing.T) {
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("no Docker to talk to")
	}
	r := New()
	ctx := context.WithoutCancel(t.Context())
	id := domain.NewID()
	network, volume := "pantalan-test-"+id, "pantalan-test-"+id+"-volume"
	if err := r.EnsureNetwork(t.Context(), network, nil); err != nil {
		t.Fatalf("EnsureNetwork: %v", err)
	}
	var names []string
	t.Cleanup(func() {
		for _, n := range names {
			_ = r.Remove(ctx, n)
		}
		_ = r.RemoveVolume(ctx, volume)
		_ = r.RemoveNetwork(ctx, network)
	})
	start := func(n int) string {
		t.Helper()
		name := "pantalan-test-" + id + "-" + string(rune('a'+n))
		names = append(names, name)
		_, err := r.Start(t.Context(), service.ContainerSpec{Name: name, Image: "busybox", Network: network, Alias: "app",
			Mounts: []service.Mount{{Volume: volume, Path: "/etc"}}, Args: []string{"sleep", "300"}})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		return name
	}
	run := func(ctr string, cmd ...string) string {
		t.Helper()
		code, out, err := r.Exec(t.Context(), ctr, cmd)
		if err != nil || code != 0 {
			t.Fatalf("%v in %s = %d %q, %v", cmd, ctr, code, out, err)
		}
		return strings.TrimSpace(out)
	}

	live := start(0)
	if got := run(live, "head", "-c", "5", "/etc/passwd"); got != "root:" {
		t.Errorf("/etc/passwd in a new Volume starts %q, want the image's, root:", got)
	}
	run(live, "sh", "-c", "echo kept > /etc/note")

	next := start(1)
	if got := run(next, "cat", "/etc/note"); got != "kept" {
		t.Errorf("the next container reads %q from the shared Volume, want kept", got)
	}
	for _, c := range []string{live, next} {
		if err := r.Remove(t.Context(), c); err != nil {
			t.Fatalf("Remove: %v", err)
		}
	}
	if got := run(start(2), "cat", "/etc/note"); got != "kept" {
		t.Errorf("a container after both are gone reads %q, want kept", got)
	}
}
