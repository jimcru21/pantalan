package domain

import (
	"regexp"
	"strings"
	"time"
)

// HTTPHealthCheck is the policy snapshotted for a Deployment. A zero
// TimeoutSeconds uses the default 60-second timeout.
type HTTPHealthCheck struct {
	Path           string
	TimeoutSeconds int
	GraceSeconds   int
}

// Timeout is the post-grace budget for the HTTP check.
func (p HTTPHealthCheck) Timeout() time.Duration {
	if p.TimeoutSeconds == 0 {
		return 60 * time.Second
	}
	return time.Duration(p.TimeoutSeconds) * time.Second
}

// Grace is the startup grace period. Successful probes can end it early.
func (p HTTPHealthCheck) Grace() time.Duration {
	return time.Duration(p.GraceSeconds) * time.Second
}

// The allowed characters also define readiness.path in template-v1.schema.json.
var readinessPath = regexp.MustCompile(`^/[A-Za-z0-9._~/-]*$`)

// Validate checks a saved policy, allowing the internal zero timeout default.
func (p HTTPHealthCheck) Validate() error {
	switch {
	case len(p.Path) > 1024:
		return InvalidField("http_health_path", "http_health_path must be at most 1024 characters")
	case p.Path != "" && (strings.HasPrefix(p.Path, "//") || !readinessPath.MatchString(p.Path)):
		return InvalidField("http_health_path", "http_health_path must start with a single / and contain only ASCII letters, digits, or . _ ~ / -")
	case p.TimeoutSeconds < 0 || p.TimeoutSeconds > 600:
		return InvalidField("http_health_timeout_seconds", "http_health_timeout_seconds must be a whole number from 1 to 600")
	case p.GraceSeconds < 0 || p.GraceSeconds > 300:
		return InvalidField("http_health_grace_seconds", "http_health_grace_seconds must be a whole number from 0 to 300")
	}
	return nil
}
