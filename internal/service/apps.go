package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// LiveMover moves what an App has live along with an edit: its routes
// when its Domains change, and its container when its network or
// Internal name does; and it keeps an edit of its Volumes apart from a
// go-live deleting removed Volumes' files. Deployer provides it, since
// go-live routes the Domains, starts the container and mounts the
// Volumes.
type LiveMover interface {
	// ChangeDomains stores a change to the App's Domains (change, given
	// the App as it is before), then serves its live Deployment at the
	// Domains it has now.
	ChangeDomains(ctx context.Context, appID string, change func(before domain.App) error) error
	// Reconnect moves the App's live container from before's Project or
	// Internal name to after's, then saves the edit (save).
	Reconnect(ctx context.Context, before, after domain.App, save func() error) error
	// Move moves the App from before's Project to after's, on another App
	// Node, deploying its live revision there, and saves the edit (save).
	Move(ctx context.Context, before, after domain.App, save func() error) error
	// ChangeVolumes stores a change to the App's Volumes (change, given
	// the App as it is before). No two changes, nor a change and the
	// deletion of removed Volumes' files after a go-live, run at once.
	ChangeVolumes(ctx context.Context, appID string, change func(before domain.App) error) error
}

type AppService struct {
	apps     AppRepository
	projects ProjectRepository
	live     LiveMover
	certs    *CertificateService
	dns      *DNSService
	// nodeTotals is Runtime.NodeTotals of App Node nodeID: what it has,
	// which no Limit may exceed.
	nodeTotals func(ctx context.Context, nodeID string) (cpus int, memory int64, err error)
	now        func() time.Time
}

func NewAppService(apps AppRepository, projects ProjectRepository, live LiveMover, certs *CertificateService, dns *DNSService, nodeTotals func(context.Context, string) (int, int64, error)) *AppService {
	return &AppService{apps: apps, projects: projects, live: live, certs: certs, dns: dns, nodeTotals: nodeTotals, now: time.Now}
}

func (s *AppService) Create(ctx context.Context, app domain.App) (domain.App, error) {
	withDefaults(&app)
	if err := app.Validate(); err != nil {
		return domain.App{}, err
	}
	app.CPULimit, app.MemoryLimitMB = nil, nil // only an update sets them
	app.ID = domain.NewID()
	app.CreatedAt = s.now().UTC()
	app.RunState = domain.AppRunning
	app.Domains = []domain.Domain{} // added one at a time, once the App exists
	app.Volumes = []domain.Volume{} // likewise
	if err := s.apps.CreateApp(ctx, app); err != nil {
		return domain.App{}, fmt.Errorf("create app: %w", err)
	}
	return app, nil
}

// Update replaces the settings of the App with ID id (name, Source,
// build type, port, Dockerfile settings, registry login; the same
// defaults as Create apply; a blank registry password keeps the saved
// one, and a blank username removes both) and returns the App. Its ID,
// creation time, env vars and Domains stay as they are, and no
// Deployment starts: the settings take effect on the next one, but for
// the Project and the Internal name. A new Project or Internal name
// moves the live container at once (see Deployer.Reconnect).
func (s *AppService) Update(ctx context.Context, id string, settings domain.App) (domain.App, error) {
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
	if err := settings.Validate(); err != nil {
		return domain.App{}, err
	}
	// Checked before Reconnect, which would make an unknown Project a network.
	to, err := s.projects.GetProject(ctx, settings.ProjectID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.App{}, domain.InvalidField("project_id", fmt.Sprintf("no Project has ID %s", settings.ProjectID))
	} else if err != nil {
		return domain.App{}, err
	}
	if settings.CPULimit != nil || settings.MemoryLimitMB != nil {
		cpus, memory, err := s.nodeTotals(ctx, to.NodeID)
		if err != nil {
			return domain.App{}, fmt.Errorf("read the Node's totals: %w", err)
		}
		if err := settings.CheckLimits(cpus, memory); err != nil {
			return domain.App{}, err
		}
	}
	from, err := s.projects.GetProject(ctx, before.ProjectID)
	if err != nil {
		return domain.App{}, err
	}
	save := func() error { return s.apps.UpdateApp(ctx, settings) }
	switch {
	case from.NodeID != to.NodeID:
		err = s.live.Move(ctx, before, settings, save)
	case before.ProjectID != settings.ProjectID || domain.InternalName(before.Name) != domain.InternalName(settings.Name):
		err = s.live.Reconnect(ctx, before, settings, save)
	default:
		err = save()
	}
	if err != nil {
		return domain.App{}, fmt.Errorf("update app: %w", err)
	}
	return s.Get(ctx, id)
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
	if authority == "" {
		authority = domain.AuthorityLetsEncrypt
	}
	d := domain.Domain{Hostname: strings.ToLower(hostname), RedirectTo: strings.ToLower(redirectTo), Enabled: true, CertificateAuthority: authority,
		ManualDNSRecord: replaceDNS != nil && !*replaceDNS, CreatedAt: s.now().UTC()}
	if err := domain.ValidateHostname(d.Hostname); err != nil {
		return domain.App{}, err
	}
	if err := domain.ValidateCertificateAuthority(authority); err != nil {
		return domain.App{}, err
	}
	if authority == domain.AuthorityCloudflareOriginCA {
		if err := s.dns.CheckOriginCA(ctx, d.Hostname); err != nil {
			return domain.App{}, err
		}
	}
	if replaceDNS == nil {
		app, err := s.apps.GetApp(ctx, appID)
		if err != nil {
			return domain.App{}, fmt.Errorf("add domain: %w", err)
		}
		if c := s.dns.Conflict(ctx, app.ProjectID, d.Hostname); c != "" {
			return domain.App{}, domain.ConflictingField("replace_dns_record", fmt.Sprintf("%s already has %s.", d.Hostname, c))
		}
	}
	var projectID string
	err := s.live.ChangeDomains(ctx, appID, func(app domain.App) error {
		if !d.Serves() {
			if err := domain.CheckRedirect(app.Domains, d); err != nil {
				return err
			}
		}
		if err := s.apps.AddDomain(ctx, appID, d); err != nil {
			return err
		}
		s.certs.Track(ctx, app.ProjectID, d)
		projectID = app.ProjectID
		return nil
	})
	if err != nil {
		return domain.App{}, fmt.Errorf("add domain: %w", err)
	}
	switch {
	case replaceDNS == nil:
		s.dns.Keep(ctx, projectID, d.Hostname)
	case *replaceDNS:
		s.dns.Replace(ctx, projectID, d.Hostname)
	}
	return s.Get(ctx, appID)
}

// RemoveDomain removes hostname, whatever its case, from the Domains of
// the App with ID appID and returns the App. The hostname stops serving
// at once, and another App may then add it, and its DNS record is
// deleted when Pantalan kept it.
// It is refused while another Domain that's on redirects to it.
func (s *AppService) RemoveDomain(ctx context.Context, appID, hostname string) (domain.App, error) {
	hostname = strings.ToLower(hostname)
	err := s.live.ChangeDomains(ctx, appID, func(app domain.App) error {
		if err := domain.RefuseIfRedirectTarget(app.Domains, hostname, "hostname"); err != nil {
			return err
		}
		if err := s.apps.RemoveDomain(ctx, appID, hostname); err != nil {
			return err
		}
		return s.certs.Drop(ctx, app.ProjectID, hostname)
	})
	if err != nil {
		return domain.App{}, fmt.Errorf("remove domain: %w", err)
	}
	s.dns.Drop(ctx, hostname)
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
	var projectID string
	var switched bool // to or from Cloudflare Origin CA
	err := s.live.ChangeDomains(ctx, appID, func(app domain.App) error {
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
		if err := s.apps.UpdateDomain(ctx, appID, d); err != nil {
			return err
		}
		s.certs.Track(ctx, app.ProjectID, d)
		isOrigin := d.CertificateAuthority == domain.AuthorityCloudflareOriginCA
		if wasOrigin && !isOrigin {
			s.certs.Revoke(ctx, app.ProjectID, hostname)
		}
		projectID, switched = app.ProjectID, wasOrigin != isOrigin
		return nil
	})
	if err != nil {
		return domain.App{}, fmt.Errorf("update domain: %w", err)
	}
	if switched && s.dns.manages(hostname) {
		s.dns.Keep(ctx, projectID, hostname)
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
	if err := s.certs.Retry(ctx, app.ProjectID, d); err != nil {
		return domain.App{}, err
	}
	return s.Get(ctx, appID)
}

// ReplaceDNSRecord replaces the records in conflict of the Domain
// hostname, whatever its case, of the App with ID appID with the A record
// Pantalan keeps (see DNSService.Replace), and returns the App.
func (s *AppService) ReplaceDNSRecord(ctx context.Context, appID, hostname string) (domain.App, error) {
	app, err := s.apps.GetApp(ctx, appID)
	if err != nil {
		return domain.App{}, err
	}
	d, ok := domain.FindDomain(app.Domains, strings.ToLower(hostname))
	if !ok {
		return domain.App{}, fmt.Errorf("domain %s of app %s: %w", hostname, appID, domain.ErrNotFound)
	}
	s.dns.Replace(ctx, app.ProjectID, d.Hostname)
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
