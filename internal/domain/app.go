// Package domain holds Pantalan's core entities and rules. It imports nothing
// from the rest of the module, so every other layer can depend on it.
package domain

import (
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
)

// BuildType selects how an app's source is turned into a container image.
type BuildType string

const (
	BuildDockerfile BuildType = "dockerfile"
	// BuildRailpack builds a repo with no Dockerfile, from its root.
	BuildRailpack BuildType = "railpack"
	// BuildImage builds nothing: the App's Image is pulled from its registry.
	BuildImage BuildType = "image"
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

// App is a deployable service: one Source (a git repository and branch,
// or an Image), served at its Domains if it has any. An App with no
// Domain is private: only Apps in its Project reach it, by its Internal
// name.
type App struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	// NodeID is the assigned App Node, not necessarily the live Deployment's Node.
	NodeID string `json:"node_id"`
	// FencedVolumeNodes are prior assignments Pantalan must not use for this App.
	FencedVolumeNodes   []string `json:"-"`
	VolumeStartRequired bool     `json:"-"` // restore is not authorization to run
	// PendingNodeID is the destination of an in-flight Node move, if any.
	PendingNodeID string    `json:"pending_node_id,omitempty"`
	Name          string    `json:"name"`
	RepoURL       string    `json:"repo_url"`
	Branch        string    `json:"branch"`
	BuildType     BuildType `json:"build_type"`
	// Image is the image reference an App whose BuildType is BuildImage
	// pulls, as docker pull takes it; "" for any other App.
	Image string `json:"image"`
	// The registry login an Image App pulls with, both or neither: ""
	// pulls anonymously. The password is never written as JSON, so no
	// response hands it out.
	RegistryUsername         string `json:"registry_username"`
	RegistryPassword         string `json:"-"`
	Port                     int    `json:"port"`                                  // port the app listens on inside its container; 0 detects it
	HTTPHealthPath           string `json:"http_health_path,omitempty"`            // empty uses the ordinary health policy
	HTTPHealthTimeoutSeconds int    `json:"http_health_timeout_seconds,omitempty"` // defaults to 60
	HTTPHealthGraceSeconds   int    `json:"http_health_grace_seconds,omitempty"`   // defaults to 0
	// The Dockerfile build's settings, all optional: the Dockerfile's path
	// ("" is "Dockerfile"), the build context ("" is the Dockerfile's
	// folder, "." the repo root), both relative to the checkout, and the
	// stage to build ("" is the last).
	DockerfilePath string `json:"dockerfile_path"`
	DockerContext  string `json:"docker_context"`
	BuildStage     string `json:"build_stage"`
	// The App's Limits, each nil for none: the CPUs (a decimal number)
	// and the memory (whole MB) its container may use. Every Deployment
	// starts its container with the Limits the App has then; builds
	// aren't limited.
	CPULimit      *float64 `json:"cpu_limit" tstype:"number | null,required"`
	MemoryLimitMB *int64   `json:"memory_limit_mb" tstype:"number | null,required"`
	// RateLimit applies to public requests on the serving App Node; nil disables it.
	RateLimit *AppRateLimit `json:"rate_limit,omitempty"`
	// A reconnecting proxy can miss intervening changes back to the same policy.
	RateLimitRevision int64 `json:"-"`
	IPBans            bool  `json:"ip_bans"`
	// Changing opt-in invalidates detections queued under the previous policy.
	IPBanRevision     AppBanRevision `json:"-"`
	HTTPAccessCapture bool           `json:"-"`
	// OutOfMemoryAt is when the kernel last killed something in its
	// container for running out of memory, while the Admin hasn't
	// dismissed it and no new Deployment has gone live since; nil for
	// none. Saving Limits keeps it: they apply from the next Deployment.
	OutOfMemoryAt *time.Time `json:"out_of_memory_at,omitempty"`
	// RunState is whether the Admin stopped the App's live Deployment;
	// it means nothing while the App has none. It is never written as
	// JSON: the App's state, worked out on read, says it.
	RunState AppRunState `json:"-"`
	// Env is never written as JSON: env values may be secrets, and only
	// the env endpoint, which reads them as dotenv text, hands them out.
	Env map[string]string `json:"-"`
	// Domains are the App's own, oldest first. Its settings never change
	// them: each Domain is added and removed on its own.
	Domains []Domain `json:"domains"`
	// Volumes are the App's own, oldest first, removed ones included until
	// their files are deleted. Each is added, changed and removed on its own.
	Volumes   []Volume  `json:"volumes"`
	CreatedAt time.Time `json:"created_at"`
}

// AppRateLimit is the effective per-client policy shared by all serving Domains.
type AppRateLimit struct {
	RequestsPerSecond int `json:"requests_per_second"`
	Burst             int `json:"burst"`
}

// AppState is where an App stands, as the Dashboard shows it: whether
// it is serving, worked out from its Deployments and its run state.
type AppState string

const (
	// AppStateNotDeployed: it has no Deployments.
	AppStateNotDeployed AppState = "not_deployed"
	// AppStateDeploying: it has no live Deployment, and its newest is on its way.
	AppStateDeploying AppState = "deploying"
	// AppStateRunning: it has a live Deployment the Admin hasn't stopped.
	AppStateRunning AppState = "running"
	// AppStateStopped: it has a live Deployment the Admin stopped.
	AppStateStopped AppState = "stopped"
	// AppStateFailed: it has no live Deployment, and its newest failed.
	AppStateFailed AppState = "failed"
)

// State is where a stands, given its newest Deployment (nil for none) and
// whether it has a live one. A newer Deployment on its way or failed
// leaves the state of an App with a live one as it is.
func (a App) State(newest *Deployment, live bool) AppState {
	switch {
	case a.RunState == AppStopped && (live || a.VolumeStartRequired && (newest == nil || newest.Status == DeploymentSuperseded)):
		return AppStateStopped
	case live:
		return AppStateRunning
	case newest == nil, newest.Status == DeploymentCancelled:
		return AppStateNotDeployed
	case newest.Status == DeploymentFailed:
		return AppStateFailed
	default:
		return AppStateDeploying
	}
}

// AppRunState is an App's run state. It is stored, since Docker's state
// alone can't tell a stop the Admin asked for from a crash.
type AppRunState string

const (
	AppRunning AppRunState = "running"
	// AppStopped: the Admin stopped it, and it stays stopped, across
	// restarts of the Node too, until Start or a new Deployment goes live.
	AppStopped AppRunState = "stopped"
)

// Domain is a public hostname that belongs to one App and either serves
// it or redirects to another Domain of the App that serves it.
type Domain struct {
	// Hostname is lowercase, and no two Domains have the same one, so it
	// is the Domain's key. It is never edited.
	Hostname string `json:"hostname"`
	// RedirectTo is the hostname of the Domain this one redirects to, a
	// serving Domain of the same App; "" when this Domain serves.
	RedirectTo string `json:"redirect_to,omitempty"`
	// Enabled is false for a Domain that's off: the proxy doesn't answer
	// for it, but its hostname stays the App's.
	Enabled bool `json:"enabled"`
	// CertificateAuthority is where the Domain's Certificate comes from.
	CertificateAuthority CertificateAuthority `json:"certificate_authority"`
	// Certificate is how the Domain's Certificate stands. It is read-only
	// and never stored: the service fills it in on read.
	Certificate Certificate `json:"certificate"`
	// DNSRecord is who keeps the Domain's DNS record. It is read-only and
	// never stored: the service fills it in on read.
	DNSRecord DNSRecord `json:"dns_record"`
	// CloudflareSSLMode is, on Cloudflare Origin CA only, the SSL mode of
	// the Domain's zone in Cloudflare; none when the Cloudflare Connection
	// doesn't see that zone. It is read-only and never stored:
	// the service reads it from Cloudflare on read.
	CloudflareSSLMode CloudflareSSLMode `json:"cloudflare_ssl_mode,omitempty"`
	// ManualDNSRecord is true when the Admin, adding the Domain, kept
	// its DNS records rather than have Pantalan replace them: its record
	// stays theirs, whatever zones the Cloudflare Connection sees.
	ManualDNSRecord bool      `json:"-"`
	CreatedAt       time.Time `json:"created_at"`
}

// DNSRecordStatus is who keeps a Domain's DNS record.
type DNSRecordStatus string

const (
	// DNSRecordManaged: Pantalan keeps its A record pointing at the
	// Public IP of its App Node, through the Cloudflare Connection.
	DNSRecordManaged DNSRecordStatus = "managed"
	// DNSRecordFailed: Pantalan keeps its A record, but its last write
	// failed; it is retried until the record is in sync.
	DNSRecordFailed DNSRecordStatus = "failed"
	// DNSRecordConflict: its hostname has records Pantalan would replace
	// (another A record, a CNAME or an AAAA one), so it keeps none until
	// the Admin confirms replacing them.
	DNSRecordConflict DNSRecordStatus = "conflict"
	// DNSRecordManual: the Admin sets its DNS record by hand.
	DNSRecordManual DNSRecordStatus = "manual"
)

// DNSRecord is how a Domain's DNS record stands.
type DNSRecord struct {
	Status DNSRecordStatus `json:"status"`
	// Error is why the last write failed while Status is failed.
	Error string `json:"error,omitempty"`
	// Conflict is what the records in conflict point at while Status is
	// conflict, such as "a CNAME record pointing at shops.example.net".
	Conflict string `json:"conflict,omitempty"`
}

// CertificateStatus is where a Domain's Certificate stands.
type CertificateStatus string

const (
	// CertificateNone: the Domain gets no Certificate (it's off, or on
	// AuthorityNone).
	CertificateNone    CertificateStatus = "none"
	CertificatePending CertificateStatus = "pending"
	CertificateIssued  CertificateStatus = "issued"
	CertificateFailed  CertificateStatus = "failed"
)

// Certificate is how a Domain's Certificate stands.
type Certificate struct {
	Status CertificateStatus `json:"status"`
	// ExpiresAt is when the Certificate served for the Domain expires,
	// whatever Status says (one is served while a switch or a renewal is
	// pending or failing); nil when none is served.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// Error is the authority's latest error while Status is failed.
	Error string `json:"error,omitempty"`
	// NextRetryAt is when the Certificate is next requested while Status
	// is failed.
	NextRetryAt *time.Time `json:"next_retry_at,omitempty"`
}

// CertificateAuthority is where a Domain's Certificate comes from.
type CertificateAuthority string

const (
	// AuthorityNone gets no Certificate: the Domain stays on plain HTTP.
	AuthorityNone        CertificateAuthority = "none"
	AuthorityLetsEncrypt CertificateAuthority = "letsencrypt"
	// AuthorityLetsEncryptStaging runs the real flow, but browsers don't
	// trust what it issues.
	AuthorityLetsEncryptStaging CertificateAuthority = "letsencrypt-staging"
	// AuthorityCloudflareOriginCA is Cloudflare's Origin CA, through the
	// Cloudflare Connection: only Cloudflare trusts what it signs, so the
	// Domain is served to browsers through Cloudflare's proxy.
	AuthorityCloudflareOriginCA CertificateAuthority = "cloudflare-origin-ca"
)

// ValidateCertificateAuthority refuses an authority Pantalan doesn't know.
func ValidateCertificateAuthority(a CertificateAuthority) error {
	switch a {
	case AuthorityNone, AuthorityLetsEncrypt, AuthorityLetsEncryptStaging, AuthorityCloudflareOriginCA:
		return nil
	}
	return InvalidField("certificate_authority", fmt.Sprintf("unknown certificate_authority %q: use none, letsencrypt, letsencrypt-staging or cloudflare-origin-ca", a))
}

// GetsCertificate reports whether d is to have a Certificate: it is on,
// with an authority other than none.
func (d Domain) GetsCertificate() bool { return d.Enabled && d.CertificateAuthority != AuthorityNone }

// Serves reports whether d serves its App rather than redirecting.
func (d Domain) Serves() bool { return d.RedirectTo == "" }

// FindDomain returns the one of domains that has hostname, and false
// when none has.
func FindDomain(domains []Domain, hostname string) (Domain, bool) {
	i := slices.IndexFunc(domains, func(d Domain) bool { return d.Hostname == hostname })
	if i < 0 {
		return Domain{}, false
	}
	return domains[i], true
}

// CheckRedirect refuses the redirect d unless its target is another of
// domains (an App's Domains) that serves, so a redirect never chains or
// loops, and, while d is on, one that's on, so it never points at a 404.
func CheckRedirect(domains []Domain, d Domain) error {
	hostname, target := d.Hostname, d.RedirectTo
	if target == hostname {
		return InvalidField("redirect_to", "a Domain can't redirect to itself")
	}
	t, ok := FindDomain(domains, target)
	switch {
	case !ok:
		return InvalidField("redirect_to", fmt.Sprintf("redirect_to must be a Domain of this App that serves it; it has no Domain %s", target))
	case !t.Serves():
		return InvalidField("redirect_to", fmt.Sprintf("redirect_to must be a Domain that serves the App; %s redirects to %s", target, t.RedirectTo))
	case d.Enabled && !t.Enabled:
		return InvalidField("redirect_to", fmt.Sprintf("redirect_to must be a Domain that's on; turn %s on first", target))
	}
	return nil
}

// RefuseIfRedirectTarget refuses, with a conflict about field, a change
// that would stop hostname serving while some of domains that are on
// redirect to it.
func RefuseIfRedirectTarget(domains []Domain, hostname, field string) error {
	var from []string
	for _, d := range domains {
		if d.Enabled && d.RedirectTo == hostname {
			from = append(from, d.Hostname)
		}
	}
	if len(from) == 0 {
		return nil
	}
	return ConflictingField(field, fmt.Sprintf("%s redirects to %s: change that redirect first", strings.Join(from, ", "), hostname))
}

// ValidateHostname refuses a hostname that isn't bare: one with a
// scheme, a path, a port or spaces would never match a request's host.
func ValidateHostname(host string) error {
	if host == "" || strings.ContainsAny(host, "/:") || strings.ContainsFunc(host, unicode.IsSpace) {
		return InvalidField("hostname", "hostname must be a bare hostname, such as shop.example.com")
	}
	return nil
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
	case a.BuildType == BuildImage &&
		(a.Image == "" || strings.ContainsFunc(a.Image, unicode.IsSpace) || strings.HasPrefix(a.Image, "-")):
		return InvalidField("image", "image must be an image reference, such as nginx or ghcr.io/acme/api:1.4")
	case a.RegistryUsername != "" && a.RegistryPassword == "":
		return InvalidField("registry_password", "a registry username needs its password")
	case a.RegistryPassword != "" && a.RegistryUsername == "":
		return InvalidField("registry_username", "a registry password needs its username")
	case a.BuildType != BuildImage && (a.RepoURL == "" || strings.HasPrefix(a.RepoURL, "-")):
		return InvalidField("repo_url", "repo_url must be a git URL")
	case sshGitHub(a.RepoURL) != "":
		return InvalidField("repo_url", fmt.Sprintf("Pantalan reads GitHub repos over https: use %s", sshGitHub(a.RepoURL)))
	case a.BuildType != BuildImage && (a.Branch == "" || strings.HasPrefix(a.Branch, "-")):
		return InvalidField("branch", "branch is invalid")
	case a.Port < 0 || a.Port > 65535:
		return InvalidField("port", "port must be between 1 and 65535, or 0 to detect it")
	case a.DockerfilePath != "" && !filepath.IsLocal(a.DockerfilePath):
		return InvalidField("dockerfile_path", "dockerfile_path must be a relative path inside the repository")
	case a.DockerContext != "" && !filepath.IsLocal(a.DockerContext):
		return InvalidField("docker_context", "docker_context must be a relative path inside the repository")
	case strings.HasPrefix(a.BuildStage, "-"):
		return InvalidField("build_stage", "build_stage is invalid")
	case a.IPBans && a.RateLimit == nil:
		return InvalidField("ip_bans", "App IP bans require a public rate limit")
	case a.RateLimit != nil && a.RateLimit.RequestsPerSecond <= 0:
		return InvalidField("rate_limit", "requests_per_second must be a positive integer")
	case a.RateLimit != nil && a.RateLimit.Burst <= 0:
		return InvalidField("rate_limit", "burst must be a positive integer")
	}
	if err := a.HealthCheck().Validate(); err != nil {
		return err
	}
	if err := ValidateEnv(a.Env); err != nil {
		return err
	}
	switch a.BuildType {
	case BuildDockerfile, BuildRailpack, BuildImage:
		return nil
	default:
		return InvalidField("build_type", fmt.Sprintf("unknown build_type %q", a.BuildType))
	}
}

// HealthCheck returns the App policy to snapshot on a new Deployment.
func (a App) HealthCheck() HTTPHealthCheck {
	return HTTPHealthCheck{Path: a.HTTPHealthPath, TimeoutSeconds: a.HTTPHealthTimeoutSeconds, GraceSeconds: a.HTTPHealthGraceSeconds}
}

// CheckLimits refuses Limits a Node with cpus CPUs and memory bytes of
// memory can't give: a CPU limit below 0.01 or above cpus, a memory
// limit below Docker's 6 MB or above memory.
func (a App) CheckLimits(cpus int, memory int64) error {
	if c := a.CPULimit; c != nil && (*c < 0.01 || *c > float64(cpus)) {
		return InvalidField("cpu_limit", fmt.Sprintf("cpu_limit must be from 0.01 to the Node's %d CPUs", cpus))
	}
	// Compared in MB, so a huge limit can't overflow into bytes.
	if m := a.MemoryLimitMB; m != nil && (*m < 6 || *m > memory>>20) {
		return InvalidField("memory_limit_mb", fmt.Sprintf("memory_limit_mb must be from 6 to the Node's %d MB", memory>>20))
	}
	return nil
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

// Links returns the IDs of the Apps among apps and the Databases among
// dbs that app links to, sorted and never nil: those in its Project,
// other than itself, whose Internal name one of its env var values
// addresses as a hostname (ADR 0007).
func Links(app App, apps []App, dbs []Database) []string {
	links := []string{}
	for _, other := range apps {
		if other.ID != app.ID && other.ProjectID == app.ProjectID && addressesHost(app.Env, InternalName(other.Name)) {
			links = append(links, other.ID)
		}
	}
	for _, db := range dbs {
		if db.ProjectID == app.ProjectID && addressesHost(app.Env, InternalName(db.Name)) {
			links = append(links, db.ID)
		}
	}
	slices.Sort(links)
	return links
}

// addressesHost reports whether a value in env has host (an Internal
// name, lowercase) as a whole hostname, in any case: after the start, "//"
// or "@", and before the end, ":", "/" or "?".
func addressesHost(env map[string]string, host string) bool {
	for _, v := range env {
		v = strings.ToLower(v)
		for off := 0; ; {
			i := strings.Index(v[off:], host)
			if i < 0 {
				break
			}
			before, after := v[:off+i], v[off+i+len(host):]
			if (before == "" || strings.HasSuffix(before, "//") || strings.HasSuffix(before, "@")) &&
				(after == "" || strings.ContainsRune(":/?", rune(after[0]))) {
				return true
			}
			off += i + 1
		}
	}
	return false
}

// GitHubRepo returns the owner and name of a repo at
// https://github.com/owner/repo (".git" optional), and false for any
// other URL.
func GitHubRepo(repoURL string) (owner, repo string, ok bool) {
	u, err := url.Parse(repoURL)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") || u.User != nil || u.RawQuery != "" {
		return "", "", false
	}
	owner, repo, _ = strings.Cut(strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git"), "/")
	if owner == "" || repo == "" || strings.Contains(repo, "/") {
		return "", "", false
	}
	return owner, repo, true
}

// sshGitHub is the https form of an SSH address of a GitHub repo
// (git@github.com:owner/repo or ssh://git@github.com/owner/repo), and ""
// for any other URL.
func sshGitHub(repoURL string) string {
	for _, prefix := range []string{"git@github.com:", "ssh://git@github.com/"} {
		if len(repoURL) > len(prefix) && strings.EqualFold(repoURL[:len(prefix)], prefix) {
			return "https://github.com/" + strings.TrimSuffix(strings.Trim(repoURL[len(prefix):], "/"), ".git")
		}
	}
	return ""
}

// SameRepo reports whether two git URLs name the same repository, ignoring
// case, a trailing slash and a ".git" suffix.
func SameRepo(a, b string) bool { return normalizeRepo(a) == normalizeRepo(b) }

func normalizeRepo(u string) string {
	u = strings.ToLower(strings.TrimSuffix(u, "/"))
	return strings.TrimSuffix(u, ".git")
}
