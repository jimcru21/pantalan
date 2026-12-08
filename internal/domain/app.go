// Package domain holds Pantalan's core entities and rules. It imports nothing
// from the rest of the module, so every other layer can depend on it.
package domain

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// BuildType selects how an app's source is turned into a container image.
type BuildType string

const (
	BuildDockerfile BuildType = "dockerfile"
	// BuildRailpack builds a repo with no Dockerfile, from its root.
	BuildRailpack BuildType = "railpack"
)

// Labels Pantalan puts on every app container it starts. AppLabel's value
// is the app's ID and DeploymentLabel's the deployment's; the Dashboard
// badges containers by AppLabel, and install.sh --purge finds them by it.
const (
	AppLabel        = "pantalan.app"
	DeploymentLabel = "pantalan.deployment"
	// ProjectLabel is on each Project's network, its value the Project's
	// ID; install.sh --purge finds the networks by it.
	ProjectLabel = "pantalan.project"
)

// App is a deployable service: one git repository served on one domain.
type App struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"project_id"`
	Name      string    `json:"name"`
	RepoURL   string    `json:"repo_url"`
	Branch    string    `json:"branch"`
	BuildType BuildType `json:"build_type"`
	Domain    string    `json:"domain"`
	Port      int       `json:"port"` // port the app listens on inside its container; 0 detects it
	// The Dockerfile build's settings, all optional: the Dockerfile's path
	// ("" is "Dockerfile"), the build context ("" is the Dockerfile's
	// folder, "." the repo root), both relative to the checkout, and the
	// stage to build ("" is the last).
	DockerfilePath string `json:"dockerfile_path"`
	DockerContext  string `json:"docker_context"`
	BuildStage     string `json:"build_stage"`
	// Env is never written as JSON: env values may be secrets, and only
	// the env endpoint, which reads them as dotenv text, hands them out.
	Env       map[string]string `json:"-"`
	CreatedAt time.Time         `json:"created_at"`
}

// Validate checks user-supplied fields. Values that become command-line
// arguments must not start with "-", or git and docker would read them as flags.
// The error is a *FieldError naming the first field that breaks a rule.
func (a App) Validate() error {
	switch {
	case a.ProjectID == "":
		return InvalidField("project_id", "project_id is required")
	case strings.TrimSpace(a.Name) == "":
		return InvalidField("name", "name is required")
	case InternalName(a.Name) == "":
		return InvalidField("name", "name needs a letter or digit, to give the App an Internal name")
	case len(InternalName(a.Name)) > 63:
		return InvalidField("name", fmt.Sprintf("name is too long: its Internal name %s has more than 63 characters", InternalName(a.Name)))
	case a.RepoURL == "" || strings.HasPrefix(a.RepoURL, "-"):
		return InvalidField("repo_url", "repo_url must be a git URL")
	case a.Branch == "" || strings.HasPrefix(a.Branch, "-"):
		return InvalidField("branch", "branch is invalid")
	case a.Domain == "" || strings.ContainsAny(a.Domain, "/: "):
		return InvalidField("domain", "domain must be a bare hostname")
	case a.Port < 0 || a.Port > 65535:
		return InvalidField("port", "port must be between 1 and 65535, or 0 to detect it")
	case a.DockerfilePath != "" && !filepath.IsLocal(a.DockerfilePath):
		return InvalidField("dockerfile_path", "dockerfile_path must be a relative path inside the repository")
	case a.DockerContext != "" && !filepath.IsLocal(a.DockerContext):
		return InvalidField("docker_context", "docker_context must be a relative path inside the repository")
	case strings.HasPrefix(a.BuildStage, "-"):
		return InvalidField("build_stage", "build_stage is invalid")
	}
	if err := ValidateEnv(a.Env); err != nil {
		return err
	}
	switch a.BuildType {
	case BuildDockerfile, BuildRailpack:
		return nil
	default:
		return InvalidField("build_type", fmt.Sprintf("unknown build_type %q", a.BuildType))
	}
}

// InternalName is the name an App answers to on its Project's network:
// name lowercased, each run of anything but a-z and 0-9 turned into one
// "-", and dashes trimmed from both ends ("My  API!" is "my-api").
func InternalName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if s := b.String(); s != "" && !strings.HasSuffix(s, "-") {
			b.WriteByte('-')
		}
	}
	return strings.TrimSuffix(b.String(), "-")
}

// SameRepo reports whether two git URLs name the same repository, ignoring
// case, a trailing slash and a ".git" suffix.
func SameRepo(a, b string) bool { return normalizeRepo(a) == normalizeRepo(b) }

func normalizeRepo(u string) string {
	u = strings.ToLower(strings.TrimSuffix(u, "/"))
	return strings.TrimSuffix(u, ".git")
}
