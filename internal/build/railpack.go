package build

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/execx"
	"github.com/pantalan/pantalan/internal/service"
)

// railpackFrontend is the BuildKit frontend that builds a Railpack plan.
const railpackFrontend = "ghcr.io/railwayapp/railpack-frontend"

// Railpack builds a repo with no Dockerfile, from its root: `railpack
// prepare` writes a build plan, then Docker's BuildKit builds it through
// buildx with the Railpack frontend. The App's env vars are build
// secrets: only their names are on the command lines, their values are in
// the environment, and a hash of the values is a build argument so a
// changed value rebuilds the layers that use it. On the Build Node, when
// On is set: railpack prepare still runs here.
type Railpack struct{ On *BuildNode }

func (r Railpack) Build(ctx context.Context, req service.BuildRequest) error {
	// The plan stays outside the checkout, which is the build context.
	plans, err := os.MkdirTemp("", "pantalan-railpack-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(plans)
	plan, info := filepath.Join(plans, "railpack-plan.json"), filepath.Join(plans, "railpack-info.json")
	names := domain.EnvNames(req.Env)
	// Pantalan's own environment comes last, so it wins over an App env
	// var of the same name (PATH, DOCKER_HOST, ...): exec uses the last.
	var env []string
	for _, name := range names {
		env = append(env, name+"="+req.Env[name])
	}
	env = append(env, os.Environ()...)

	args := []string{"prepare", "--plan-out", plan, "--info-out", info}
	for _, name := range names {
		args = append(args, "--env", name) // a bare name: railpack reads its value from the environment
	}
	prepare := exec.CommandContext(ctx, "railpack", append(args, req.Dir)...)
	prepare.Env = env
	if err := execx.Stream(prepare, req.Logs); err != nil {
		return err
	}
	frontend, err := frontendFor(info)
	if err != nil {
		return err
	}

	hash := sha256.Sum256([]byte(domain.FormatEnv(req.Env)))
	args = []string{"buildx", "build", "--file", plan,
		"--build-arg", "BUILDKIT_SYNTAX=" + frontend,
		"--build-arg", "secrets-hash=" + hex.EncodeToString(hash[:])}
	// Each secret reads a variable named by Pantalan, so the build gets the
	// App's value even for a name Pantalan's own environment has too.
	buildEnv := os.Environ()
	if r.On != nil {
		if buildEnv, err = r.On.env(ctx); err != nil {
			return err
		}
	}
	for i, name := range names {
		src := "PANTALAN_BUILD_SECRET_" + strconv.Itoa(i)
		args = append(args, "--secret", "id="+name+",env="+src)
		buildEnv = append(buildEnv, src+"="+req.Env[name])
	}
	build := exec.CommandContext(ctx, "docker", append(args, "--tag", req.Image, "--load", req.Dir)...)
	build.Env = buildEnv
	return execx.Stream(build, req.Logs)
}

// frontendFor is the frontend image of the Railpack version that wrote
// the plan, as Railpack recommends: the installer pins the railpack
// binary, and so the frontend with it. A development build of railpack
// has no released frontend of its own and gets the latest.
func frontendFor(infoFile string) (string, error) {
	b, err := os.ReadFile(infoFile)
	if err != nil {
		return "", err
	}
	var info struct {
		RailpackVersion string `json:"railpackVersion"`
	}
	if err := json.Unmarshal(b, &info); err != nil {
		return "", fmt.Errorf("read %s: %w", infoFile, err)
	}
	if info.RailpackVersion == "" || info.RailpackVersion == "dev" {
		return railpackFrontend, nil
	}
	return railpackFrontend + ":v" + info.RailpackVersion, nil
}
