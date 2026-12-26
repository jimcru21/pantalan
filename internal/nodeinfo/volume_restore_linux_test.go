package nodeinfo

import (
	"fmt"
	"net/http"
	"syscall"
	"testing"
	"time"
)

func TestVolumeRestoreMeasuresDockerVolumeFilesystem(t *testing.T) {
	d := fakeDockerd(t, "1.47", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.47/info":
			fmt.Fprint(w, `{"DockerRootDir":"/custom-docker"}`)
		case "/v1.47/containers/json":
			fmt.Fprint(w, `[]`)
		default:
			t.Errorf("unexpected Docker request %s", r.URL)
			http.NotFound(w, r)
		}
	})
	available := uint64(100)
	d.statfs = func(path string, st *syscall.Statfs_t) error {
		if path == "/custom-docker/volumes" {
			st.Bavail, st.Frsize, st.Bsize = available, 4096, 65536
			st.Files, st.Ffree = 500, 300
			st.Fsid.X__val = [2]int32{1, 2}
		} else {
			st.Bavail, st.Bsize = 10, 1024
		}
		return nil
	}
	space, err := d.VolumeRestoreSpace(t.Context())
	if err != nil || space.FreeBytes != 409600 || space.BlockBytes != 4096 || space.FreeInodes != 300 || !space.InodesKnown || space.Filesystem != [2]int32{1, 2} {
		t.Fatalf("local Volume capacity: %+v, %v", space, err)
	}
	now := time.Now()
	agent := AgentReader{Host: NewSampler(Host{}, nil, time.Now), Docker: d, Now: func() time.Time { return now }, RestoreSpace: d.VolumeRestoreSpaceAt}
	before := agent.Read(t.Context()).RestoreSpace
	available = 50
	after := agent.Read(t.Context()).RestoreSpace
	if before == nil || after == nil || before.FreeBytes != 409600 || after.FreeBytes != 204800 || after.Root != "/custom-docker/volumes" {
		t.Fatalf("added Node reused stale Volume capacity: before %+v, after %+v", before, after)
	}
}
