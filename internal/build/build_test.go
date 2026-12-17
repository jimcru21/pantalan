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

// sha256Empty is the sha256 of no env vars at all.
const sha256Empty = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func dockerfileBuild(t *testing.T, env map[string]string) (src string) {
	t.Helper()
	src = t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "Dockerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	if err := (Dockerfile{}).Build(t.Context(), service.BuildRequest{Dir: src, Image: "app:1", Logs: &logs, Env: env}); err != nil {
		t.Fatalf("Build: %v\n%s", err, logs.String())
	}
	return src
}

func TestADockerfileBuildSeesTheAppsEnvVarsAsBuildSecrets(t *testing.T) {
	dir := fakeTools(t, "dev")
	pantalans := os.Getenv("PATH")

	src := dockerfileBuild(t, map[string]string{"API_KEY": "s3cret", "PATH": "/the/apps/bin"})

	build := lines(t, filepath.Join(dir, "docker.args"))
	hash, ok := strings.CutPrefix(build[4], "PANTALAN_ENV_HASH=")
	if !ok || len(hash) != 64 || hash == sha256Empty {
		t.Fatalf("docker %q: want a sha256 PANTALAN_ENV_HASH build arg at 4", build)
	}
	want := []string{"build", "--file", src + "/Dockerfile",
		"--build-arg", "PANTALAN_ENV_HASH=" + hash,
		"--secret", "id=API_KEY,env=PANTALAN_BUILD_SECRET_0",
		"--secret", "id=PATH,env=PANTALAN_BUILD_SECRET_1",
		"--tag", "app:1", src}
	if !slices.Equal(build, want) {
		t.Errorf("docker %q\nwant   %q", build, want)
	}
	if args := strings.Join(build, " "); strings.Contains(args, "s3cret") || strings.Contains(args, "/the/apps/bin") {
		t.Errorf("a value is on docker's command line: %s", args)
	}
	env := lines(t, filepath.Join(dir, "docker.env"))
	if env[0] != "" {
		t.Errorf("docker's environment has API_KEY=%q, want it unset: the value is only the secret's", env[0])
	}
	if env[1] != "s3cret" || env[2] != "/the/apps/bin" {
		t.Errorf("the build secrets API_KEY, PATH = %q, %q, want the App's s3cret, /the/apps/bin", env[1], env[2])
	}
	if env[3] != pantalans {
		t.Errorf("docker ran with PATH=%q, want Pantalan's own %q", env[3], pantalans)
	}

	dockerfileBuild(t, map[string]string{"API_KEY": "changed", "PATH": "/the/apps/bin"})
	if again := lines(t, filepath.Join(dir, "docker.args"))[4]; again == "PANTALAN_ENV_HASH="+hash {
		t.Errorf("a changed value kept PANTALAN_ENV_HASH %s, so the steps after ARG PANTALAN_ENV_HASH would reuse their cache", hash)
	}
}

func TestADockerfileBuildWithNoEnvVarsBuildsAsBefore(t *testing.T) {
	dir := fakeTools(t, "dev")

	src := dockerfileBuild(t, nil)

	want := []string{"build", "--file", src + "/Dockerfile",
		"--build-arg", "PANTALAN_ENV_HASH=" + sha256Empty, "--tag", "app:1", src}
	if build := lines(t, filepath.Join(dir, "docker.args")); !slices.Equal(build, want) {
		t.Errorf("docker %q\nwant   %q", build, want)
	}
}
