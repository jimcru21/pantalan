package build

import (
	"slices"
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
