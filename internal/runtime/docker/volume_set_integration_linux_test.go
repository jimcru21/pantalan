package docker

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

func TestVolumeSetDockerResumeAndDeploymentUseSelectedVolumes(t *testing.T) {
	r := New()
	if _, err := exec.Command("docker", "version").Output(); err != nil {
		t.Skip("no Docker to talk to")
	}
	node := NewVolumeSets(r)
	root, err := node.volumeRoot(t.Context())
	mustCaptureTest(t, err)
	if _, err := os.ReadDir(root); err != nil {
		t.Skipf("no direct access to Docker's Volume directories: %v", err)
	}
	app, dep, set := domain.NewID(), domain.NewID(), domain.NewID()
	netName := "pantalan-test-" + app
	mustCaptureTest(t, r.EnsureNetwork(t.Context(), netName, nil))
	dirs := []service.VolumeRestoreVolume{{ID: "one", Path: "/data"}, {ID: "two", Path: "/etc"}}
	ctx := context.WithoutCancel(t.Context())
	t.Cleanup(func() {
		_ = r.Remove(ctx, netName+"-next")
		_ = r.Remove(ctx, netName+"-original")
		for _, v := range dirs {
			_ = r.RemoveVolume(ctx, setVolumeName(app, v.ID))
		}
		_ = r.RemoveNetwork(ctx, netName)
		_ = os.RemoveAll(filepath.Join(root, ".pantalan-volume-sets", app))
		_ = os.Remove(filepath.Join(root, ".pantalan-volume-sets", app+".lock"))
	})
	start := func(suffix, rev string, noCopy bool) string {
		t.Helper()
		spec := service.ContainerSpec{Name: netName + suffix, Image: "busybox", Network: netName, Alias: "app", Args: []string{"sleep", "120"}, Labels: map[string]string{domain.AppLabel: app, domain.DeploymentLabel: rev}}
		for _, v := range dirs {
			spec.Mounts = append(spec.Mounts, service.Mount{Volume: setVolumeName(app, v.ID), Path: v.Path, NoCopy: noCopy})
		}
		c, err := r.Start(t.Context(), spec)
		mustCaptureTest(t, err)
		return c.ID
	}
	run := func(ctr, user, command string) string {
		t.Helper()
		out, err := r.command(t.Context(), "exec", "--user", user, ctr, "sh", "-ec", command).CombinedOutput()
		if err != nil {
			t.Fatalf("exec %q: %v\n%s", command, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	original := start("-original", dep, false)
	run(original, "0:0", "echo old >/data/payload; chmod 755 /data; test -s /etc/passwd")
	req := service.VolumeSetRequest{ID: set, AppID: app, DeploymentID: dep, ContainerID: original, Volumes: dirs}
	call := func(action service.VolumeSetAction, archive service.VolumeRestoreArchive) {
		t.Helper()
		req.Action = action
		reply, err := node.VolumeSet(t.Context(), req, archive)
		if err != nil || reply.Problem != "" {
			t.Fatalf("%s: %+v, %v", action, reply, err)
		}
	}
	call(service.VolumeSetCheck, nil)
	call(service.VolumeSetStop, nil)
	call(service.VolumeSetReserve, nil)
	call(service.VolumeSetStage, testSetArchive(func(_ context.Context, parent string) (string, error) {
		dir, err := os.MkdirTemp(parent, ".test-")
		mustCaptureTest(t, err)
		one := filepath.Join(dir, "one")
		mustCaptureTest(t, os.Mkdir(one, 0o750))
		payload := filepath.Join(one, "payload")
		mustCaptureTest(t, os.WriteFile(payload, []byte("restored\n"), 0o640))
		for _, p := range []string{one, payload} {
			mustCaptureTest(t, os.Chown(p, 1234, 2345))
		}
		mustCaptureTest(t, os.Mkdir(filepath.Join(dir, "two"), 0o755))
		return dir, nil
	}))
	req.Sequence, req.Restored = 1, true
	call(service.VolumeSetSwitch, nil)
	if running, err := r.Running(t.Context(), original); err != nil || running {
		t.Fatalf("restore left container running: %v, %v", running, err)
	}
	mustCaptureTest(t, r.Resume(t.Context(), original))
	if got := run(original, "1234:2345", "stat -c '%u:%g %a' /data/payload; cat /data/payload; test ! -e /etc/passwd; echo write >/data/later"); got != "1234:2345 640\nrestored" {
		t.Fatalf("resumed container saw %q", got)
	}
	nextRev := domain.NewID()
	next := start("-next", nextRev, true)
	if got := run(next, "1234:2345", "cat /data/payload /data/later; test ! -e /etc/passwd"); got != "restored\nwrite" {
		t.Fatalf("new Deployment saw %q", got)
	}
	mustCaptureTest(t, r.Remove(t.Context(), original))
	req.DeploymentID, req.ContainerID = nextRev, next
	call(service.VolumeSetStop, nil)
	req.Sequence, req.Restored = 2, false
	call(service.VolumeSetSwitch, nil)
	mustCaptureTest(t, r.Resume(t.Context(), next))
	if got := run(next, "0:0", "cat /data/payload; test ! -e /data/later; test -s /etc/passwd"); got != "old" {
		t.Fatalf("rollback did not switch the whole set: %q", got)
	}
	p := filepath.Join(root, ".pantalan-volume-sets", app, set, "data", "one", "later")
	if data, err := os.ReadFile(p); err != nil || string(data) != "write\n" {
		t.Fatal(fmt.Errorf("rollback lost displaced writes: %q, %v", data, err))
	}
	call(service.VolumeSetDiscard, nil)
}
