package service

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// LiveMover moves what an App has live along with an edit: its
// container when its network or Internal name does; and it keeps an
// edit of its Volumes apart from a go-live deleting removed Volumes'
// files. Deployer provides it, since go-live starts the container and
// mounts the Volumes.
type LiveMover interface {
	// Reconnect moves the App's live container from before's Project or
	// Internal name to after's, then saves the edit (save).
	Reconnect(ctx context.Context, before, after domain.App, save func() error) error
	// ChangeVolumes stores a change to the App's Volumes (change, given
	// the App as it is before). No two changes, nor a change and the
	// deletion of removed Volumes' files after a go-live, run at once.
	ChangeVolumes(ctx context.Context, appID string, change func(before domain.App) error) error
}

type AppService struct {
	apps     AppRepository
	projects ProjectRepository
	nodes    *NodeService
	live     LiveMover
	// serving has a Domain edit's route, Certificate and DNS record
	// follow it.
	serving *Serving
	certs   *CertificateService
	dns     *DNSService
	// nodeTotals is Runtime.NodeTotals of App Node nodeID: what it has,
	// which no Limit may exceed.
	nodeTotals func(ctx context.Context, nodeID string) (cpus int, memory int64, err error)
	now        func() time.Time
	// Keep concurrent settings requests from reconnecting against stale membership.
	settings sync.Mutex
}

func NewAppService(apps AppRepository, projects ProjectRepository, nodes *NodeService, live LiveMover, serving *Serving, certs *CertificateService, dns *DNSService, nodeTotals func(context.Context, string) (int, int64, error)) *AppService {
	return &AppService{apps: apps, projects: projects, nodes: nodes, live: live, serving: serving, certs: certs, dns: dns, nodeTotals: nodeTotals, now: time.Now}
}

func (s *AppService) Create(ctx context.Context, app domain.App) (domain.App, error) {
	app, err := s.prepareNewApp(ctx, app)
	if err != nil {
		return domain.App{}, err
	}
	return s.createPreparedApp(ctx, app)
}

func (s *AppService) prepareNewApp(ctx context.Context, app domain.App) (domain.App, error) {
	withDefaults(&app)
	if err := app.Validate(); err != nil {
		return domain.App{}, err
	}
	if _, err := s.appProject(ctx, app.ProjectID); err != nil {
		return domain.App{}, err
	}
	nodeID, err := s.nodes.SelectAppNode(ctx, app.NodeID)
	if err != nil {
		return domain.App{}, err
	}
	app.NodeID = nodeID
	app.CPULimit, app.MemoryLimitMB = nil, nil // only an update sets them
	app.ID = domain.NewID()
	app.CreatedAt = s.now().UTC()
	app.IPBanRevision = domain.AppBanRevision(0).WithEnabled(app.IPBans)
	app.RunState = domain.AppRunning
	app.Domains = []domain.Domain{} // added one at a time, once the App exists
	app.Volumes = []domain.Volume{} // likewise
	return app, nil
}

func (s *AppService) createPreparedApp(ctx context.Context, app domain.App) (domain.App, error) {
	if err := s.apps.CreateApp(ctx, app); err != nil {
		return domain.App{}, fmt.Errorf("create app: %w", err)
	}
	return app, nil
}

// HTTPHealthCheckUpdate replaces only the supplied App health settings.
type HTTPHealthCheckUpdate struct {
	Path           *string
	TimeoutSeconds *int
	GraceSeconds   *int
}

func (h HTTPHealthCheckUpdate) Apply(app *domain.App) error {
	if h.Path != nil {
		// Template paths are not subject to the limit on Admin overrides.
		if len(*h.Path) > 1024 && *h.Path != app.HTTPHealthPath {
			return domain.InvalidField("http_health_path", "http_health_path must be at most 1024 characters")
		}
		app.HTTPHealthPath = *h.Path
	}
	if h.TimeoutSeconds != nil {
		app.HTTPHealthTimeoutSeconds = *h.TimeoutSeconds
	}
	if h.GraceSeconds != nil {
		app.HTTPHealthGraceSeconds = *h.GraceSeconds
	}
	return nil
}

// Update replaces the settings of the App with ID id (name, Source,
// build type, port, Dockerfile settings, registry login; the same
// defaults as Create apply; a blank registry password keeps the saved
// one, and a blank username removes both) and returns the App. Its ID,
// creation time, env vars and Domains stay as they are, and no
// Deployment starts. The Project and the Internal name change at once
// (see Deployer.Reconnect). RateLimit is only replaced when setRateLimit
// is true. Individual health settings are only replaced when supplied.
func (s *AppService) Update(ctx context.Context, id string, settings domain.App, setRateLimit bool, ipBans *bool, health HTTPHealthCheckUpdate) (domain.App, error) {
	s.settings.Lock()
	defer s.settings.Unlock()

	withDefaults(&settings)
	settings.ID, settings.Env = id, nil
	before, err := s.apps.GetApp(ctx, id)
	if err != nil {
		return domain.App{}, err
	}
	// The password is write-only: a blank one keeps the saved one. A blank
	// username removes both, whatever password is sent.
	if settings.RegistryUsername == "" {
		settings.RegistryPassword = ""
	} else if settings.RegistryPassword == "" {
		settings.RegistryPassword = before.RegistryPassword
	}
	if !setRateLimit {
		settings.RateLimit = before.RateLimit
	}
	settings.HTTPHealthPath = before.HTTPHealthPath
	settings.HTTPHealthTimeoutSeconds = before.HTTPHealthTimeoutSeconds
	settings.HTTPHealthGraceSeconds = before.HTTPHealthGraceSeconds
	if err := health.Apply(&settings); err != nil {
		return domain.App{}, err
	}
	settings.IPBans = before.IPBans && settings.RateLimit != nil
	if ipBans != nil {
		settings.IPBans = *ipBans
	}
	settings.IPBanRevision = before.IPBanRevision.WithEnabled(settings.IPBans)
	bansChanged := settings.IPBanRevision != before.IPBanRevision
	settings.RateLimitRevision = before.RateLimitRevision
	policyChanged := !reflect.DeepEqual(before.RateLimit, settings.RateLimit)
	if policyChanged {
		settings.RateLimitRevision++
	}
	if err := settings.Validate(); err != nil {
		return domain.App{}, err
	}
	// Checked before Reconnect, which would make an unknown Project a network.
	if _, err := s.appProject(ctx, settings.ProjectID); err != nil {
		return domain.App{}, err
	}
	settings.NodeID = before.NodeID
	if settings.CPULimit != nil || settings.MemoryLimitMB != nil {
		cpus, memory, err := s.nodeTotals(ctx, settings.NodeID)
		if err != nil {
			return domain.App{}, fmt.Errorf("read the Node's totals: %w", err)
		}
		if err := settings.CheckLimits(cpus, memory); err != nil {
			return domain.App{}, err
		}
	}
	save := func() error { return s.apps.UpdateApp(ctx, settings) }
	switch {
	case before.ProjectID != settings.ProjectID || domain.InternalName(before.Name) != domain.InternalName(settings.Name):
		err = s.live.Reconnect(ctx, before, settings, save)
	default:
		err = save()
	}
	if err != nil {
		return domain.App{}, fmt.Errorf("update app: %w", err)
	}
	if policyChanged || bansChanged {
		s.serving.rateLimitChanged(ctx, settings)
	}
	return s.Get(ctx, id)
}

func (s *AppService) appProject(ctx context.Context, id string) (domain.Project, error) {
	p, err := s.projects.GetProject(ctx, id)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Project{}, domain.InvalidField("project_id", fmt.Sprintf("no Project has ID %s", id))
	}
	return p, err
}

// AddDomain adds hostname, lowercased, to the Domains of the App with ID
// appID and returns the App. With redirectTo "" the Domain serves the
// App's live Deployment at once (with nothing live, its next go-live
// serves it); otherwise it redirects to redirectTo, which must be a
// serving Domain of the App. Its Certificate authority is authority,
// Let's Encrypt when that is "". In a zone the Cloudflare Connection
// sees, its DNS record is then kept (see DNSService.Keep). replaceDNS is
// the Admin's answer to a conflict there: with none (nil), a conflict
// refuses the Domain, saying what the records point at; true replaces
// them (see DNSService.Replace) and false leaves the record to the Admin
// for good (domain.Domain.ManualDNSRecord).
func (s *AppService) AddDomain(ctx context.Context, appID, hostname, redirectTo string, authority domain.CertificateAuthority, replaceDNS *bool) (domain.App, error) {
	d, err := s.prepareDomain(ctx, hostname, redirectTo, authority, replaceDNS)
	if err != nil {
		return domain.App{}, err
	}
	if replaceDNS == nil {
		app, err := s.apps.GetApp(ctx, appID)
		if err != nil {
			return domain.App{}, fmt.Errorf("add domain: %w", err)
		}
		if err := s.checkDomainDNS(ctx, app, d.Hostname); err != nil {
			return domain.App{}, err
		}
	}
	err = s.serving.ChangeDomains(ctx, appID, replaceDNS != nil && *replaceDNS, func(app domain.App) error {
		if !d.Serves() {
			if err := domain.CheckRedirect(app.Domains, d); err != nil {
				return err
			}
		}
		return s.apps.AddDomain(ctx, appID, d)
	})
	if err != nil {
		return domain.App{}, fmt.Errorf("add domain: %w", err)
	}
	return s.Get(ctx, appID)
}

func (s *AppService) prepareDomain(ctx context.Context, hostname, redirectTo string, authority domain.CertificateAuthority, replaceDNS *bool) (domain.Domain, error) {
	if authority == "" {
		authority = domain.AuthorityLetsEncrypt
	}
	d := domain.Domain{
		Hostname: strings.ToLower(hostname), RedirectTo: strings.ToLower(redirectTo), Enabled: true, CertificateAuthority: authority,
		ManualDNSRecord: replaceDNS != nil && !*replaceDNS, CreatedAt: s.now().UTC(),
	}
	if err := domain.ValidateHostname(d.Hostname); err != nil {
		return domain.Domain{}, err
	}
	if err := domain.ValidateCertificateAuthority(authority); err != nil {
		return domain.Domain{}, err
	}
	if authority == domain.AuthorityCloudflareOriginCA {
		if err := s.dns.CheckOriginCA(ctx, d.Hostname); err != nil {
			return domain.Domain{}, err
		}
	}
	return d, nil
}

func (s *AppService) checkDomainDNS(ctx context.Context, app domain.App, hostname string) error {
	if c := s.dns.Conflict(ctx, app, hostname); c != "" {
		return domain.ConflictingField("replace_dns_record", fmt.Sprintf("%s already has %s.", hostname, c))
	}
	return nil
}

// RemoveDomain removes hostname, whatever its case, from the Domains of
// the App with ID appID and returns the App. The hostname stops serving
// at once, and another App may then add it, and its DNS record is
// deleted when Pantalan kept it.
// It is refused while another Domain that's on redirects to it.
func (s *AppService) RemoveDomain(ctx context.Context, appID, hostname string) (domain.App, error) {
	hostname = strings.ToLower(hostname)
	err := s.serving.ChangeDomains(ctx, appID, false, func(app domain.App) error {
		if err := domain.RefuseIfRedirectTarget(app.Domains, hostname, "hostname"); err != nil {
			return err
		}
		return s.apps.RemoveDomain(ctx, appID, hostname)
	})
	if err != nil {
		return domain.App{}, fmt.Errorf("remove domain: %w", err)
	}
	return s.Get(ctx, appID)
}

// UpdateDomain changes the Domain hostname, whatever its case, of the App
// with ID appID, and returns the App: a non-nil redirectTo makes it
// redirect there, or serve when it is "", and a non-nil enabled turns it
// on or off, and a non-nil authority sets its Certificate authority. The
// routes change at once. A Domain that another Domain that's on
// redirects to can't be made a redirect or turned off. Cloudflare Origin
// CA is refused where the Cloudflare Connection can't sign for it (see
// DNSService.CheckOriginCA); its Certificate is revoked once the Domain
// leaves it, and its kept record is proxied only while it is on it.
func (s *AppService) UpdateDomain(ctx context.Context, appID, hostname string, redirectTo *string, enabled *bool, authority *domain.CertificateAuthority) (domain.App, error) {
	hostname = strings.ToLower(hostname)
	if authority != nil {
		if err := domain.ValidateCertificateAuthority(*authority); err != nil {
			return domain.App{}, err
		}
	}
	err := s.serving.ChangeDomains(ctx, appID, false, func(app domain.App) error {
		d, ok := domain.FindDomain(app.Domains, hostname)
		if !ok {
			return fmt.Errorf("domain %s of app %s: %w", hostname, appID, domain.ErrNotFound)
		}
		wasOrigin := d.CertificateAuthority == domain.AuthorityCloudflareOriginCA
		if authority != nil && *authority == domain.AuthorityCloudflareOriginCA && !wasOrigin {
			if err := s.dns.CheckOriginCA(ctx, hostname); err != nil {
				return err
			}
		}
		if redirectTo != nil {
			d.RedirectTo = strings.ToLower(*redirectTo)
		}
		if enabled != nil {
			d.Enabled = *enabled
		}
		if authority != nil {
			d.CertificateAuthority = *authority
		}
		if !d.Serves() {
			if err := domain.CheckRedirect(app.Domains, d); err != nil {
				return err
			}
			if err := domain.RefuseIfRedirectTarget(app.Domains, d.Hostname, "redirect_to"); err != nil {
				return err
			}
		} else if !d.Enabled {
			if err := domain.RefuseIfRedirectTarget(app.Domains, d.Hostname, "enabled"); err != nil {
				return err
			}
		}
		return s.apps.UpdateDomain(ctx, appID, d)
	})
	if err != nil {
		return domain.App{}, fmt.Errorf("update domain: %w", err)
	}
	return s.Get(ctx, appID)
}

// RetryCertificate requests the Certificate of the Domain hostname,
// whatever its case, of the App with ID appID again at once when it
// failed, its retries starting over, and returns the App. It is refused
// for a Domain that's off or on none.
func (s *AppService) RetryCertificate(ctx context.Context, appID, hostname string) (domain.App, error) {
	app, err := s.apps.GetApp(ctx, appID)
	if err != nil {
		return domain.App{}, err
	}
	d, ok := domain.FindDomain(app.Domains, strings.ToLower(hostname))
	if !ok {
		return domain.App{}, fmt.Errorf("domain %s of app %s: %w", hostname, appID, domain.ErrNotFound)
	}
	if err := s.certs.Retry(ctx, app, d); err != nil {
		return domain.App{}, err
	}
	return s.Get(ctx, appID)
}

// ReplaceDNSRecord replaces the records in conflict of the Domain
// hostname, whatever its case, of the App with ID appID with the A record
// Pantalan keeps (see DNSService.Replace), and returns the App. A Domain
// the Admin set by hand is Pantalan's to keep again (ADR 0016).
func (s *AppService) ReplaceDNSRecord(ctx context.Context, appID, hostname string) (domain.App, error) {
	app, err := s.apps.GetApp(ctx, appID)
	if err != nil {
		return domain.App{}, err
	}
	d, ok := domain.FindDomain(app.Domains, strings.ToLower(hostname))
	if !ok {
		return domain.App{}, fmt.Errorf("domain %s of app %s: %w", hostname, appID, domain.ErrNotFound)
	}
	if d.ManualDNSRecord {
		if err := s.apps.SetManualDNSRecord(ctx, d.Hostname, false); err != nil {
			return domain.App{}, err
		}
	}
	s.dns.Replace(ctx, d.Hostname)
	return s.Get(ctx, appID)
}

// SetEnv replaces the env vars of the App with ID id. Like an Update, it
// starts no Deployment: the env vars take effect on the next one.
func (s *AppService) SetEnv(ctx context.Context, id string, env map[string]string) error {
	if err := domain.ValidateEnv(env); err != nil {
		return err
	}
	if err := s.apps.SetAppEnv(ctx, id, env); err != nil {
		return fmt.Errorf("set env of app: %w", err)
	}
	return nil
}

// withDefaults fills in what app leaves out, and empties the settings of
// the Source it doesn't have: an Image App keeps no repository, branch or
// Dockerfile settings, and a git App no Image.
func withDefaults(app *domain.App) {
	if app.BuildType == "" {
		app.BuildType = domain.BuildDockerfile
	}
	if app.BuildType == domain.BuildImage {
		app.RepoURL, app.Branch, app.DockerfilePath, app.DockerContext, app.BuildStage = "", "", "", "", ""
		return
	}
	app.Image, app.RegistryUsername, app.RegistryPassword = "", "", ""
	if app.Branch == "" {
		app.Branch = "main"
	}
}

// DismissOutOfMemory clears the App's out-of-memory notice.
func (s *AppService) DismissOutOfMemory(ctx context.Context, id string) error {
	return s.apps.SetAppOutOfMemory(ctx, id, nil)
}

// Get returns the App with ID id, with how each Domain's Certificate
// and DNS record stand.
func (s *AppService) Get(ctx context.Context, id string) (domain.App, error) {
	app, err := s.apps.GetApp(ctx, id)
	if err == nil {
		s.certs.fill(&app)
		s.dns.fill(ctx, &app)
	}
	return app, err
}

// List returns every App, with how each Domain's Certificate and DNS
// record stand.
func (s *AppService) List(ctx context.Context) ([]domain.App, error) {
	apps, err := s.apps.ListApps(ctx)
	for i := range apps {
		s.certs.fill(&apps[i])
		s.dns.fill(ctx, &apps[i])
	}
	return apps, err
}

// FindByRepo returns the apps that track branch of repoURL; webhooks use it
// to decide what a push should deploy.
func (s *AppService) FindByRepo(ctx context.Context, repoURL, branch string) ([]domain.App, error) {
	return s.apps.FindAppsByRepo(ctx, repoURL, branch)
}
