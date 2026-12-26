package docker

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/pantalan/pantalan/internal/service"
)

func TestVolumeRestoreObservesDockerMountsAndMissingContainer(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "docker")
	script := `#!/bin/sh
case "$5" in
  missing) echo 'Error: No such object: missing' >&2; exit 1 ;;
  running) echo '{"running":true,"mounts":[{"Type":"volume","Name":"pantalan-app-volume-one","Destination":"/data"},{"Type":"bind","Destination":"/cache"}]}' ;;
  *) echo 'Docker daemon disconnected' >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	r := &Runtime{bin: bin}
	got, err := r.VolumeRestoreContainer(t.Context(), "running")
	want := service.Mount{Volume: "pantalan-app-volume-one", Path: "/data"}
	if err != nil || !got.ContainerPresent || !got.Running || len(got.Mounts) != 1 || got.Mounts[0] != want {
		t.Fatalf("running restore target: %+v, %v", got, err)
	}
	if got, err := r.VolumeRestoreContainer(t.Context(), "missing"); err != nil || got.ContainerPresent {
		t.Fatalf("missing restore target: %+v, %v", got, err)
	}
	if _, err := r.VolumeRestoreContainer(t.Context(), "disconnected"); err == nil {
		t.Fatal("Docker connection failure was accepted as a missing container")
	}
}
