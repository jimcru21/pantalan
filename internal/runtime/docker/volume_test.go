package docker

import (
	"context"
	"os/exec"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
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
