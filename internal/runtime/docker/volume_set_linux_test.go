package docker

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/pantalan/pantalan/internal/service"
)

func TestVolumeSetAdapterRestoresReconcilesAndRollsBack(t *testing.T) {
	for _, scenario := range []string{"complete", "other active mount", "disk full while staging", "canceled before switch", "interrupted mid-switch", "disk full mid-switch", "reply lost after switch"} {
		t.Run(scenario, func(t *testing.T) {
			r, root := volumeSetDocker(t)
			node := NewVolumeSets(r)
			req := service.VolumeSetRequest{ID: "set", AppID: "app", Volumes: []service.VolumeRestoreVolume{{ID: "one", Path: "/one"}, {ID: "two", Path: "/two"}}}
			call := func(ctx context.Context, action service.VolumeSetAction, archive service.VolumeRestoreArchive) (service.VolumeSetReply, error) {
				t.Helper()
				req.Action = action
				return node.VolumeSet(ctx, req, archive)
			}
			must := func(action service.VolumeSetAction, archive service.VolumeRestoreArchive) service.VolumeSetReply {
				t.Helper()
				reply, err := call(t.Context(), action, archive)
				if err != nil || reply.Problem != "" {
					t.Fatalf("%s: %+v, %v", action, reply, err)
				}
				return reply
			}
			check := func(want string) {
				t.Helper()
				for _, v := range req.Volumes {
					data, err := os.ReadFile(filepath.Join(root, "pantalan-app-volume-"+v.ID, "_data", "payload"))
					if err != nil || string(data) != want+v.ID {
						t.Fatalf("mounted %s = %q, %v; want %s", v.ID, data, err, want+v.ID)
					}
				}
			}
			if scenario == "other active mount" {
				t.Setenv("SET_WRITER", "yes")
				reply, err := call(t.Context(), service.VolumeSetCheck, nil)
				if err != nil || !strings.Contains(reply.Problem, "still mounts") {
					t.Fatalf("did not reject other writer: %+v, %v", reply, err)
				}
				check("old-")
				return
			}
			must(service.VolumeSetCheck, nil)
			must(service.VolumeSetStop, nil)
			must(service.VolumeSetReserve, nil)
			archive := testSetArchive(func(_ context.Context, parent string) (string, error) {
				dir, err := os.MkdirTemp(parent, ".test-")
				mustCaptureTest(t, err)
				if scenario == "disk full while staging" {
					mustCaptureTest(t, os.Remove(dir))
					return "", unix.ENOSPC
				}
				for _, v := range req.Volumes {
					mustCaptureTest(t, os.Mkdir(filepath.Join(dir, v.ID), 0o750))
					mustCaptureTest(t, os.WriteFile(filepath.Join(dir, v.ID, "payload"), []byte("new-"+v.ID), 0o640))
				}
				return dir, nil
			})
			if scenario == "disk full while staging" {
				reply, err := call(t.Context(), service.VolumeSetStage, archive)
				if err != nil || !strings.Contains(reply.Problem, unix.ENOSPC.Error()) {
					t.Fatalf("wrong staging error: %+v, %v", reply, err)
				}
				must(service.VolumeSetDiscard, nil)
				check("old-")
				return
			}
			must(service.VolumeSetStage, archive)
			check("old-")
			req.Sequence, req.Restored = 1, true
			if scenario == "canceled before switch" || scenario == "interrupted mid-switch" || scenario == "disk full mid-switch" {
				switchCtx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if scenario == "canceled before switch" {
					cancel()
				} else {
					exchange := node.exchange
					calls := 0
					node.exchange = func(left, right string) error {
						calls++
						if scenario == "disk full mid-switch" && calls == 2 {
							return unix.ENOSPC
						}
						e := exchange(left, right)
						if scenario == "interrupted mid-switch" {
							cancel()
						}
						return e
					}
				}
				reply, err := call(switchCtx, service.VolumeSetSwitch, nil)
				if scenario == "disk full mid-switch" {
					if !strings.Contains(reply.Problem, unix.ENOSPC.Error()) {
						t.Fatalf("wrong switch error: %+v, %v", reply, err)
					}
				} else if !errors.Is(err, context.Canceled) {
					t.Fatalf("interrupted switch: %v", err)
				}
				node = NewVolumeSets(r) // new process, same disk; no automatic continuation
				req.Restored = false
				if reply := must(service.VolumeSetReconcile, nil); reply.Restored {
					t.Fatal("reconciliation advanced the interrupted restore")
				}
				check("old-")
				req.Restored = true
				reply, err = call(t.Context(), service.VolumeSetSwitch, nil)
				if reply.Problem == "" || err != nil {
					t.Fatalf("a late switch escaped reconciliation: %+v, %v", reply, err)
				}
				check("old-")
				return
			}
			must(service.VolumeSetSwitch, nil)
			if scenario == "reply lost after switch" {
				node = NewVolumeSets(r)
				req.Restored = false
				if reply := must(service.VolumeSetReconcile, nil); !reply.Restored {
					t.Fatal("reconciliation lost a committed selection")
				}
			}
			check("new-")
			info, err := os.Stat(filepath.Join(root, "pantalan-app-volume-one", "_data", "payload"))
			if err != nil || info.Mode().Perm() != 0o640 {
				t.Fatalf("mounted permissions = %v, %v", info, err)
			}
			req.Restored = true
			if reply := must(service.VolumeSetMeasure, nil); reply.RetainedBytes <= 0 {
				t.Fatal("retained disk use not available")
			}
			mustCaptureTest(t, os.WriteFile(filepath.Join(root, "pantalan-app-volume-two", "_data", "payload"), []byte("writes"), 0o640))
			req.Sequence, req.Restored = 2, false
			must(service.VolumeSetSwitch, nil)
			check("old-")
			must(service.VolumeSetDiscard, nil)
			check("old-")
		})
	}
}

func TestVolumeSetRejectsNonemptyReplacement(t *testing.T) {
	r, root := volumeSetDocker(t)
	req := service.VolumeSetRequest{
		Action: service.VolumeSetCheck, ID: "replacement", AppID: "app", CleanTarget: true,
		Volumes: []service.VolumeRestoreVolume{{ID: "one", Path: "/one"}, {ID: "two", Path: "/two"}},
	}
	node := NewVolumeSets(r)
	assertCheck := func(want string) {
		t.Helper()
		reply, err := node.VolumeSet(t.Context(), req, nil)
		if err != nil || want == "" && reply.Problem != "" || !strings.Contains(reply.Problem, want) {
			t.Fatalf("check = %+v, %v; want problem %q", reply, err, want)
		}
	}
	assertCheck("not empty")
	for _, v := range req.Volumes {
		mustCaptureTest(t, os.Remove(filepath.Join(root, "pantalan-app-volume-"+v.ID, "_data", "payload")))
	}
	t.Setenv("SET_STALE_APP", "yes")
	assertCheck("already has an App container")
	t.Setenv("SET_STALE_APP", "")
	assertCheck("")
}

type testSetArchive func(context.Context, string) (string, error)

func (f testSetArchive) Extract(ctx context.Context, parent string) (string, error) {
	return f(ctx, parent)
}

func (testSetArchive) WriteArchive(context.Context, io.Writer) error {
	return errors.New("unexpected stream")
}

func volumeSetDocker(t *testing.T) (*Runtime, string) {
	t.Helper()
	dockerRoot := t.TempDir()
	root := filepath.Join(dockerRoot, "volumes")
	for _, id := range []string{"one", "two"} {
		dir := filepath.Join(root, "pantalan-app-volume-"+id, "_data")
		mustCaptureTest(t, os.MkdirAll(dir, 0o700))
		mustCaptureTest(t, os.WriteFile(filepath.Join(dir, "payload"), []byte("old-"+id), 0o600))
	}
	t.Setenv("SET_DOCKER_ROOT", dockerRoot)
	bin := filepath.Join(t.TempDir(), "docker-fake")
	mustCaptureTest(t, os.WriteFile(bin, []byte(`#!/bin/sh
set -eu
case "$1,$2" in
info,*) printf '%s' "$SET_DOCKER_ROOT" ;;
volume,inspect) printf '{"Driver":"local","Mountpoint":"%s/volumes/%s/_data"}' "$SET_DOCKER_ROOT" "$5" ;;
volume,create) : ;;
ps,*) if [ "${SET_WRITER:-}" = yes ]; then printf 'writer\n'; fi
      if [ "${SET_STALE_APP:-}" = yes ]; then printf 'stale\n'; fi ;;
container,inspect) printf '{"ID":"writer","Mounts":[{"Type":"bind","Source":"%s/volumes/pantalan-app-volume-two/_data","Destination":"/data"}]}' "$SET_DOCKER_ROOT" ;;
*) exit 2 ;;
esac
`), 0o700))
	return &Runtime{bin: bin}, root
}
