package build

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/service"
)

func TestADockerfileBuildUsesTheAppsPathContextAndStage(t *testing.T) {
	cases := []struct {
		name string
		req  service.BuildRequest
		want []string
	}{
		{"the defaults", service.BuildRequest{},
			[]string{"build", "--file", "/src/Dockerfile", "--tag", "app:1", "/src"}},
		{"a Dockerfile in a subfolder builds in that folder", service.BuildRequest{DockerfilePath: "services/api/Dockerfile"},
			[]string{"build", "--file", "/src/services/api/Dockerfile", "--tag", "app:1", "/src/services/api"}},
		{"context . is the repo root", service.BuildRequest{DockerfilePath: "services/api/Dockerfile", DockerContext: "."},
			[]string{"build", "--file", "/src/services/api/Dockerfile", "--tag", "app:1", "/src"}},
		{"a context of its own", service.BuildRequest{DockerContext: "web"},
			[]string{"build", "--file", "/src/Dockerfile", "--tag", "app:1", "/src/web"}},
		{"a stage is the target", service.BuildRequest{BuildStage: "runtime"},
			[]string{"build", "--file", "/src/Dockerfile", "--target=runtime", "--tag", "app:1", "/src"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.req.Dir, tc.req.Image = "/src", "app:1"
			if got := dockerBuildArgs(tc.req); !slices.Equal(got, tc.want) {
				t.Errorf("docker args = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestADockerfileOrContextLeadingOutsideTheCheckoutThroughASymlinkIsRefused(t *testing.T) {
	fakeTools(t, "dev")
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "Dockerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(outside, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		desc, link string
		req        service.BuildRequest
		want       string
	}{
		{"the Dockerfile", "Dockerfile", service.BuildRequest{}, "the Dockerfile Dockerfile leads outside the repository"},
		{"the context", "web", service.BuildRequest{DockerContext: "web"}, "the build context web leads outside the repository"},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(dir, tc.link)); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(outside, tc.link), filepath.Join(dir, tc.link)); err != nil {
				t.Fatal(err)
			}
			tc.req.Dir, tc.req.Image, tc.req.Logs = dir, "app:1", &bytes.Buffer{}

			err := (Dockerfile{}).Build(t.Context(), tc.req)

			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Build = %v, want %q", err, tc.want)
			}
		})
	}
}
