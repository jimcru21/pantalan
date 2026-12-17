// Package build turns a source checkout into a container image.
package build

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/pantalan/pantalan/internal/execx"
	"github.com/pantalan/pantalan/internal/service"
)

// Dockerfile builds with the App's Dockerfile: by default the one at the
// root of the repository, with its folder as the build context. The
// App's env vars are build secrets, as for Railpack, and their hash is
// the PANTALAN_ENV_HASH build argument (ADR 0018). On the Build Node,
// when On is set.
type Dockerfile struct{ On *BuildNode }

func (d Dockerfile) Build(ctx context.Context, req service.BuildRequest) error {
	file, buildContext := dockerPaths(req)
	if err := inCheckout(req.Dir, file, "Dockerfile"); err != nil {
		return err
	}
	if err := inCheckout(req.Dir, buildContext, "build context"); err != nil {
		return err
	}
	s := secretsOf(req.Env)
	args := dockerBuildArgs(req, append([]string{"--build-arg", "PANTALAN_ENV_HASH=" + s.hash}, s.args...)...)
	env := os.Environ()
	if d.On != nil {
		var err error
		if env, err = d.On.env(ctx); err != nil {
			return err
		}
		// buildx's docker-container builder keeps the image to itself
		// unless told to load it (#282).
		args = slices.Insert(args, len(args)-1, "--load")
	}
	build := exec.CommandContext(ctx, "docker", args...)
	build.Env = append(env, s.env...)
	return execx.Stream(build, req.Logs)
}

// dockerPaths are the Dockerfile and the build context, relative to the checkout.
func dockerPaths(req service.BuildRequest) (file, buildContext string) {
	file = req.DockerfilePath
	if file == "" {
		file = "Dockerfile"
	}
	buildContext = filepath.Dir(file)
	if req.DockerContext != "" {
		buildContext = req.DockerContext
	}
	return file, buildContext
}

// dockerBuildArgs are docker build's arguments, with extra before the tag.
func dockerBuildArgs(req service.BuildRequest, extra ...string) []string {
	file, buildContext := dockerPaths(req)
	args := []string{"build", "--file", filepath.Join(req.Dir, file)}
	if req.BuildStage != "" {
		args = append(args, "--target="+req.BuildStage)
	}
	args = append(args, extra...)
	return append(args, "--tag", req.Image, filepath.Join(req.Dir, buildContext))
}

// inCheckout refuses path, relative to the checkout dir, when it is
// missing or leads outside dir once its symlinks are followed: the App's
// settings are checked as text when saved, but a repo's symlinks only
// show here.
func inCheckout(dir, path, what string) error {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(dir, path))
	if err != nil {
		return fmt.Errorf("the %s %s is not in the repository", what, path)
	}
	if rel, err := filepath.Rel(root, resolved); err != nil || !filepath.IsLocal(rel) {
		return fmt.Errorf("the %s %s leads outside the repository", what, path)
	}
	return nil
}
