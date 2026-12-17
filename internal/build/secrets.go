package build

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"

	"github.com/pantalan/pantalan/internal/domain"
)

// secrets are an App's env vars as BuildKit build secrets (ADR 0018):
// args names each one on the docker command line, env holds the values,
// to append to the docker process's environment, and hash is a sha256 of
// the formatted env vars, for a build argument so a changed value
// rebuilds the layers that use it.
type secrets struct {
	args, env []string
	hash      string
}

// secretsOf is env as build secrets. Each secret reads a variable named
// by Pantalan, so the build gets the App's value even for a name
// Pantalan's own environment has too.
func secretsOf(env map[string]string) secrets {
	sum := sha256.Sum256([]byte(domain.FormatEnv(env)))
	s := secrets{hash: hex.EncodeToString(sum[:])}
	for i, name := range domain.EnvNames(env) {
		src := "PANTALAN_BUILD_SECRET_" + strconv.Itoa(i)
		s.args = append(s.args, "--secret", "id="+name+",env="+src)
		s.env = append(s.env, src+"="+env[name])
	}
	return s
}
