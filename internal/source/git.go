// Package source fetches application source code.
package source

import (
	"context"
	"encoding/base64"
	"os"
	"os/exec"

	"github.com/pantalan/pantalan/internal/execx"
)

// Git fetches a single revision with the git CLI.
type Git struct{}

// Fetch uses init+fetch rather than clone because clone --branch cannot
// check out a bare commit SHA, which is what push webhooks send.
// A token reaches git only through its environment, as an extra header
// for https://github.com/: never on its command line (execx errors and
// process lists show that), in the URL or in the checkout's .git/config.
func (Git) Fetch(ctx context.Context, repoURL, ref, dir, token string) (string, error) {
	steps := [][]string{
		{"init", "--quiet", dir},
		{"-C", dir, "fetch", "--quiet", "--depth", "1", repoURL, ref},
		{"-C", dir, "checkout", "--quiet", "FETCH_HEAD"},
	}
	for _, args := range steps {
		if _, err := execx.Output(git(ctx, token, args...)); err != nil {
			return "", err
		}
	}
	return execx.Output(git(ctx, "", "-C", dir, "rev-parse", "HEAD"))
}

func git(ctx context.Context, token string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	// Fail instead of hanging forever on a credentials prompt.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if token != "" {
		basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
		cmd.Env = append(cmd.Env, "GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0=http.https://github.com/.extraHeader",
			"GIT_CONFIG_VALUE_0=Authorization: Basic "+basic)
	}
	return cmd
}
