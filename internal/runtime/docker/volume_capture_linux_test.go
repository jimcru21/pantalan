package docker

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"golang.org/x/sys/unix"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/execx"
	"github.com/pantalan/pantalan/internal/service"
)

func TestVolumeCaptureStagesCiphertextAndHandlesPriorState(t *testing.T) {
	for _, tc := range []struct {
		name, mode, problem string
		prior               service.VolumeCapturePriorState
		staged, stopped     bool
	}{
		{name: "running", prior: service.VolumeCaptureRestarted, staged: true},
		{name: "stopped", prior: service.VolumeCaptureUnchanged, staged: true, stopped: true},
		{name: "forced", mode: "forced", problem: "did not shut down gracefully", prior: service.VolumeCaptureRestarted},
		{name: "timeout", problem: "deadline exceeded", prior: service.VolumeCaptureRestarted},
		{name: "closed UTC window", problem: "capture window closed", prior: service.VolumeCaptureUnchanged},
		{name: "capture error", problem: "unsafe or unrepresentable symlink", prior: service.VolumeCaptureRestarted},
		{name: "restart failure", mode: "restart-failed", prior: service.VolumeCaptureRestartFailed, staged: true, stopped: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, req, data, source, state, key := newVolumeCaptureDocker(t, tc.mode)
			if tc.name == "stopped" {
				req.WasRunning = false
				mustCaptureTest(t, os.WriteFile(state, []byte("exited"), 0o600))
			}
			if tc.name == "closed UTC window" {
				req.StartBefore = time.Now().Add(-time.Minute)
			}
			reply, err := c.VolumeCapture(t.Context(), req)
			if err != nil || reply.Problem != "" {
				t.Fatalf("prepare = %+v, %v", reply, err)
			}
			if tc.name == "timeout" {
				req.Timeout = time.Nanosecond
			}
			if tc.name == "capture error" {
				mustCaptureTest(t, os.Symlink("/outside", filepath.Join(source, "outside")))
			}
			req.Action = service.VolumeCaptureRun
			reply, err = c.VolumeCapture(t.Context(), req)
			if err != nil || tc.problem == "" && reply.Problem != "" || !strings.Contains(reply.Problem, tc.problem) || reply.TimedOut != (tc.name == "timeout") {
				t.Fatalf("capture = %+v, %v; want problem %q", reply, err, tc.problem)
			}
			// Simulate a fresh helper after the capture, with only the Node journal.
			c = NewVolumeCapturer(c.runtime, data)
			req.Action, req.Resume = service.VolumeCaptureFinish, req.WasRunning
			reply, err = c.VolumeCapture(t.Context(), req)
			if err != nil || reply.PriorState != tc.prior || (reply.Bytes != 0) != tc.staged || (reply.Problem != "") != (tc.prior == service.VolumeCaptureRestartFailed) {
				t.Fatalf("finish = %+v, %v; want %s, staged %v", reply, err, tc.prior, tc.staged)
			}
			current, err := os.ReadFile(state)
			mustCaptureTest(t, err)
			if (string(current) == "exited") != tc.stopped {
				t.Fatalf("original container = %q; want stopped %v", current, tc.stopped)
			}
			staged, err := StagedVolumeCapturePath(data, req.ID)
			mustCaptureTest(t, err)
			if _, err := os.Stat(filepath.Join(filepath.Dir(staged), "capture.partial")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("partial capture was not discarded: %v", err)
			}
			f, err := os.Open(staged)
			if !tc.staged {
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("failed capture left a staged file: %v", err)
				}
				return
			}
			mustCaptureTest(t, err)
			defer f.Close()
			decrypted, err := age.Decrypt(f, key)
			mustCaptureTest(t, err)
			unzip, err := gzip.NewReader(decrypted)
			mustCaptureTest(t, err)
			defer unzip.Close()
			a := tar.NewReader(unzip)
			for {
				h, err := a.Next()
				mustCaptureTest(t, err)
				if h.Name == "0/data" {
					contents, err := io.ReadAll(a)
					mustCaptureTest(t, err)
					if string(contents) != "payload" {
						t.Fatalf("captured Volume contains %q", contents)
					}
					break
				}
			}
		})
	}
}

func TestVolumeCaptureRejectsUnsafePreflightWithoutStopping(t *testing.T) {
	for _, tc := range []struct{ name, mode, problem string }{
		{"pending mount changes", "", "pending Volume changes"},
		{"missing source data", "missing", "source Volume"},
		{"active third-party mounts", "writer", "still mounts"},
		{"not enough staging space", "", "not enough free space"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, req, data, src, state, _ := newVolumeCaptureDocker(t, tc.mode)
			switch tc.name {
			case "pending mount changes":
				req.Volumes[0].Path = "/changed"
			case "not enough staging space":
				var disk unix.Statfs_t
				mustCaptureTest(t, unix.Statfs(data, &disk))
				mustCaptureTest(t, os.Truncate(filepath.Join(src, "data"), int64(disk.Bavail)*disk.Bsize+1<<20))
			}
			req.Action = service.VolumeCaptureCheck
			reply, err := c.VolumeCapture(t.Context(), req)
			if err != nil || !strings.Contains(reply.Problem, tc.problem) {
				t.Fatalf("preflight = %+v, %v; want problem %q", reply, err, tc.problem)
			}
			if current, err := os.ReadFile(state); err != nil || string(current) != "running" {
				t.Fatalf("preflight interrupted the App: %q, %v", current, err)
			}
		})
	}
}

func TestVolumeCaptureRealDockerGracefulStop(t *testing.T) {
	ctx := t.Context()
	root, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{.DockerRootDir}}").Output()
	if err != nil {
		t.Skip("no Docker to talk to")
	}
	if _, err := os.ReadDir(filepath.Join(strings.TrimSpace(string(root)), "volumes")); err != nil {
		t.Skip("no direct read access to Docker volumes")
	}
	r := New()
	id, app := domain.NewID(), domain.NewID()
	volume := "pantalan-" + app + "-volume-files"
	name := "pantalan-test-capture-" + id
	t.Cleanup(func() {
		cleanup := context.WithoutCancel(ctx)
		_ = r.Remove(cleanup, name)
		_ = r.RemoveVolume(cleanup, volume)
	})
	ctr, err := execx.Output(r.command(ctx, "run", "--detach", "--name", name,
		"--label", domain.AppLabel+"="+app, "--label", domain.DeploymentLabel+"="+id, "--restart", "unless-stopped",
		"--mount", "type=volume,source="+volume+",target=/data", "busybox",
		"sh", "-c", `trap 'echo graceful > /data/stopped; exit 0' TERM; touch /data/ready; while :; do sleep 0.1; done`))
	mustCaptureTest(t, err)
	dir := filepath.Join(strings.TrimSpace(string(root)), "volumes", volume, "_data")
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("the App did not start: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	key, err := age.GenerateX25519Identity()
	mustCaptureTest(t, err)
	req := service.VolumeCaptureRequest{
		ID: id, AppID: app, ContainerID: ctr, DeploymentID: id, WasRunning: true,
		Recipient: key.Recipient().String(), Timeout: 5 * time.Second,
		Volumes: []service.VolumeCaptureMount{{ID: "files", Name: volume, Path: "/data"}},
	}
	c := NewVolumeCapturer(r, t.TempDir())
	for _, action := range []service.VolumeCaptureAction{service.VolumeCapturePrepare, service.VolumeCaptureRun, service.VolumeCaptureFinish} {
		req.Action, req.Resume = action, action == service.VolumeCaptureFinish
		reply, err := c.VolumeCapture(ctx, req)
		if err != nil || reply.Problem != "" || action == service.VolumeCaptureFinish && (reply.Bytes == 0 || reply.PriorState != service.VolumeCaptureRestarted) {
			t.Fatalf("%s = %+v, %v", action, reply, err)
		}
	}
	stopped, err := os.ReadFile(filepath.Join(dir, "stopped"))
	if err != nil || string(stopped) != "graceful\n" {
		t.Fatalf("the App did not handle its stop signal: %q, %v", stopped, err)
	}
	running, err := r.Running(ctx, ctr)
	if err != nil || !running {
		t.Fatalf("the original container is not running: %v", err)
	}
}

func TestVolumeCaptureArtifactRequiresFinishedCaptureAndItsAppIdentity(t *testing.T) {
	c, req, data, _, _, _ := newVolumeCaptureDocker(t, "")
	ctx := t.Context()
	for _, step := range []service.VolumeCaptureAction{service.VolumeCapturePrepare, service.VolumeCaptureRun} {
		req.Action = step
		if reply, err := c.VolumeCapture(ctx, req); err != nil || reply.Problem != "" {
			t.Fatalf("%s: %+v, %v", step, reply, err)
		}
	}
	if f, err := c.OpenVolumeCapture(ctx, req.AppID, req.ID); err == nil {
		f.Close()
		t.Fatal("opened ciphertext before prior-state handling")
	}
	if err := c.DiscardVolumeCapture(ctx, req.AppID, req.ID); err == nil {
		t.Fatal("discarded ciphertext while the capture was pending")
	}
	req.Action, req.Resume = service.VolumeCaptureFinish, true
	reply, err := c.VolumeCapture(ctx, req)
	if err != nil || reply.Problem != "" || reply.Bytes <= 0 {
		t.Fatalf("finish: %+v, %v", reply, err)
	}
	for _, app := range []string{"wrong-app", "../app"} {
		if f, err := c.OpenVolumeCapture(ctx, app, req.ID); err == nil {
			f.Close()
			t.Fatal("opened a different App's staging")
		}
		if err := c.DiscardVolumeCapture(ctx, app, req.ID); err == nil {
			t.Fatal("discarded a different App's staging")
		}
	}
	f, err := c.OpenVolumeCapture(ctx, req.AppID, req.ID)
	mustCaptureTest(t, err)
	defer f.Close()
	n, err := io.Copy(io.Discard, f)
	mustCaptureTest(t, err)
	if n != reply.Bytes {
		t.Fatalf("staging contained %d bytes, want %d", n, reply.Bytes)
	}
	mustCaptureTest(t, c.DiscardVolumeCapture(ctx, req.AppID, req.ID))
	mustCaptureTest(t, c.DiscardVolumeCapture(ctx, req.AppID, req.ID))
	path, err := StagedVolumeCapturePath(data, req.ID)
	mustCaptureTest(t, err)
	if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging directory survived discard: %v", err)
	}
}

func newVolumeCaptureDocker(t *testing.T, mode string) (*VolumeCapturer, service.VolumeCaptureRequest, string, string, string, *age.X25519Identity) {
	t.Helper()
	data := t.TempDir()
	source := t.TempDir()
	state := filepath.Join(data, "state")
	mustCaptureTest(t, os.WriteFile(state, []byte("running"), 0o600))
	mustCaptureTest(t, os.WriteFile(filepath.Join(source, "data"), []byte("payload"), 0o600))
	t.Setenv("CAPTURE_TEST_STATE", state)
	t.Setenv("CAPTURE_TEST_SOURCE", source)
	t.Setenv("CAPTURE_TEST_MODE", mode)
	bin := filepath.Join(data, "docker-fake")
	mustCaptureTest(t, os.WriteFile(bin, []byte(`#!/bin/sh
set -eu
state=$(cat "$CAPTURE_TEST_STATE")
case "$1" in
container)
  case "$5" in
  original)
    pid=0 exitcode=0 started=first
    if [ "$state" = running ]; then pid=42; fi
    if [ "$state" = resumed ]; then state=running pid=43 started=second; fi
    if [ "$state" = exited ] && [ "$CAPTURE_TEST_MODE" = forced ]; then exitcode=137; fi
    printf '{"ID":"original","Config":{"Labels":{"pantalan.app":"app","pantalan.deployment":"deploy"}},"State":{"Status":"%s","Pid":%s,"ExitCode":%s,"StartedAt":"%s"},"Mounts":[{"Type":"volume","Name":"pantalan-app-volume-files","Source":"%s","Destination":"/data"}]}' "$state" "$pid" "$exitcode" "$started" "$CAPTURE_TEST_SOURCE"
    ;;
  writer) printf '{"ID":"writer","Mounts":[{"Type":"bind","Source":"%s/subdir","Destination":"/work"}]}' "$CAPTURE_TEST_SOURCE" ;;
  *) exit 2 ;;
  esac ;;
volume)
  if [ "$CAPTURE_TEST_MODE" = missing ]; then exit 1; fi
  printf '{"Driver":"local","Mountpoint":"%s"}' "$CAPTURE_TEST_SOURCE" ;;
ps)
  if [ "$state" != exited ]; then printf 'original\n'; fi
  if [ "$CAPTURE_TEST_MODE" = writer ]; then printf 'writer\n'; fi
  : ;;
stop) printf exited > "$CAPTURE_TEST_STATE" ;;
update) : ;;
start)
  if [ "$CAPTURE_TEST_MODE" = restart-failed ]; then exit 1; fi
  printf resumed > "$CAPTURE_TEST_STATE" ;;
*) exit 2 ;;
esac
`), 0o700))
	key, err := age.GenerateX25519Identity()
	mustCaptureTest(t, err)
	req := service.VolumeCaptureRequest{
		ID: "capture", Action: service.VolumeCapturePrepare, AppID: "app", DeploymentID: "deploy",
		ContainerID: "original", Recipient: key.Recipient().String(), WasRunning: true, Timeout: 5 * time.Second,
		Volumes: []service.VolumeCaptureMount{{ID: "files", Path: "/data", Name: "pantalan-app-volume-files"}},
	}
	return NewVolumeCapturer(&Runtime{bin: bin}, data), req, data, source, state, key
}

func mustCaptureTest(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
