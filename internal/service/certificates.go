package service

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// Certificates is where Domains' Certificates come from: the certificate
// authorities, and the files they leave.
type Certificates interface {
	// Obtain requests a Certificate for hostname from authority and
	// returns when it expires once it is issued, or the authority's error.
	// It may take minutes.
	Obtain(ctx context.Context, hostname string, authority domain.CertificateAuthority) (expires time.Time, err error)
	// Held returns when the Certificate held for hostname from authority
	// expires, and false when none is held.
	Held(ctx context.Context, hostname string, authority domain.CertificateAuthority) (expires time.Time, ok bool)
	// Forget deletes the Certificates and private keys held for hostname,
	// from every authority.
	Forget(ctx context.Context, hostname string) error
}

// Retries of a failed Certificate request: after firstRetry, then each
// time twice as long, up to lastRetry, forever. That is at most 4
// requests in any hour, each costing at most one failed validation (only
// tls-alpn-01 is tried, see internal/letsencrypt), so it stays under Let's
// Encrypt's 5 failed validations per hostname per hour.
const (
	firstRetry = 5 * time.Minute
	lastRetry  = time.Hour
)

// nearExpiry is how long before it expires a Certificate whose renewal
// keeps failing turns its Domain failed. autocert renews from 30 days
// before, so by then renewal has been failing for weeks.
const nearExpiry = 7 * 24 * time.Hour

// CertificateService gets each Domain that's on and has a Let's Encrypt
// authority its Certificate, whether or not its App is live, retries a
// failed request, and keeps how each stands. That is held in memory
// only: Recover rebuilds it at startup from the Certificates held.
type CertificateService struct {
	apps          AppRepository
	projects      ProjectRepository
	notifications *NotificationService
	certs         Certificates
	log           *slog.Logger
	now           func() time.Time
	after         func(time.Duration) <-chan time.Time

	noHTTPS error

	mu sync.Mutex
	// hosts is, by hostname, each Domain that is to get a Certificate.
	hosts map[string]*certificateRequest
}

// certificateRequest is one Domain's Certificate from one authority.
// Guarded by CertificateService.mu.
type certificateRequest struct {
	authority domain.CertificateAuthority
	// cert is how it stands; its ExpiresAt is the served Certificate's.
	cert  domain.Certificate
	delay time.Duration // before the last retry scheduled; 0 before any
	// served is the authority whose issued Certificate the HTTPS listener
	// serves: authority once it is issued, the previous authority while
	// a switch waits for it, AuthorityNone for none.
	served domain.CertificateAuthority
}

type CertificateDeps struct {
	Apps         AppRepository
	Certificates Certificates
	Log          *slog.Logger
	// Now and After are the clock retries and expiry are timed by; nil
	// means time.Now and time.After.
	Now   func() time.Time
	After func(time.Duration) <-chan time.Time
	// NoHTTPS is why the HTTPS listener isn't up, nil when it is: without
	// it, every Let's Encrypt Domain is failed and none is requested.
	NoHTTPS error
	// Projects names a Domain's Project in its Notifications.
	Projects ProjectRepository
	// Notifications records a Notification for each failed Certificate
	// request; nil records none.
	Notifications *NotificationService
}

func NewCertificateService(deps CertificateDeps) *CertificateService {
	c := &CertificateService{apps: deps.Apps, projects: deps.Projects, notifications: deps.Notifications, certs: deps.Certificates, log: deps.Log, now: deps.Now, after: deps.After, noHTTPS: deps.NoHTTPS, hosts: map[string]*certificateRequest{}}
	if c.now == nil {
		c.now = time.Now
	}
	if c.after == nil {
		c.after = time.After
	}
	return c
}

// Recover takes up every Domain's Certificate at startup: one held is
// issued, and one missing is requested. Call it once, before the
// listeners run.
func (c *CertificateService) Recover(ctx context.Context) error {
	apps, err := c.apps.ListApps(ctx)
	if err != nil {
		return fmt.Errorf("list apps: %w", err)
	}
	for _, app := range apps {
		for _, d := range app.Domains {
			c.Track(ctx, d)
		}
	}
	return nil
}

// Track takes up d as it is stored now. A Domain that's on with a Let's
// Encrypt authority is issued when its Certificate is held, however near
// its expiry (the daily CheckExpiry judges that), or else requested in
// the background; Track never waits for that. A failed one is requested
// again at once, its retries starting over. Any other Domain gets no
// Certificate. Without HTTPS, every Domain that would get one is failed.
func (c *CertificateService) Track(ctx context.Context, d domain.Domain) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !d.GetsCertificate() {
		// Its files stay, for when it's back. Accepted limit (#113): a
		// Domain turned off after its Certificate was loaded may still
		// renew until the next restart, as autocert renews whatever it has
		// loaded and can't be told to stop.
		delete(c.hosts, d.Hostname)
		return
	}
	r := &certificateRequest{authority: d.CertificateAuthority, served: domain.AuthorityNone}
	previous, tracked := c.hosts[d.Hostname]
	retry := tracked && previous.authority == r.authority
	if retry && previous.cert.Status != domain.CertificateFailed {
		return
	}
	c.hosts[d.Hostname] = r
	if c.noHTTPS != nil {
		r.cert = domain.Certificate{Status: domain.CertificateFailed, Error: fmt.Sprintf("Pantalan isn't serving HTTPS: %v", c.noHTTPS)}
		return
	}
	if tracked { // a switch or a retry: HTTPS keeps working meanwhile
		r.served, r.cert.ExpiresAt = previous.served, previous.cert.ExpiresAt
	}
	// A retry asks again even with one held: that one is near expiry.
	if expires, ok := c.certs.Held(ctx, d.Hostname, r.authority); ok && !retry {
		r.cert, r.served = issued(expires), r.authority
		return
	}
	r.cert.Status = domain.CertificatePending
	go c.obtain(context.WithoutCancel(ctx), d.Hostname, r)
}

// Retry requests d's failed Certificate again at once, its retries
// starting over. It is refused for a Domain that's off or on none.
func (c *CertificateService) Retry(ctx context.Context, d domain.Domain) error {
	switch {
	case !d.Enabled:
		return domain.ConflictingField("enabled", "the Domain is off: turn it on to get its Certificate")
	case !d.GetsCertificate():
		return domain.ConflictingField("certificate_authority", "the Domain gets no Certificate: pick a Let's Encrypt authority")
	}
	c.Track(ctx, d)
	return nil
}

// Drop stops HTTPS for hostname, a Domain removed, and deletes its
// Certificates from every authority.
func (c *CertificateService) Drop(ctx context.Context, hostname string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.hosts, hostname)
	if err := c.certs.Forget(ctx, hostname); err != nil {
		return fmt.Errorf("delete the certificates of %s: %w", hostname, err)
	}
	return nil
}

func (c *CertificateService) obtain(ctx context.Context, hostname string, r *certificateRequest) {
	expires, err := c.certs.Obtain(ctx, hostname, r.authority)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.hosts[hostname] != r {
		return // the Domain changed meanwhile
	}
	if err != nil {
		c.log.Warn("certificate request failed", "domain", hostname, "authority", r.authority, "err", err)
		c.fail(hostname, r, r.cert.ExpiresAt, err)
		return
	}
	if expires.Sub(c.now()) <= nearExpiry {
		c.failNearExpiry(hostname, r, expires)
		return
	}
	c.log.Info("certificate issued", "domain", hostname, "authority", r.authority, "expires", expires)
	r.cert, r.served = issued(expires), r.authority
}

// failNearExpiry turns r failed: its Certificate, expiring at expires,
// has not been renewed. Call it with c.mu held.
func (c *CertificateService) failNearExpiry(hostname string, r *certificateRequest, expires time.Time) {
	c.log.Warn("certificate near expiry is not renewed", "domain", hostname, "authority", r.authority, "expires", expires)
	r.served = r.authority
	c.fail(hostname, r, issued(expires).ExpiresAt, fmt.Errorf("the Certificate expires %s and renewing it keeps failing", expires.UTC().Format(time.RFC3339)))
}

// fail turns r failed with err, still serving the Certificate expiring
// at expires if any, and schedules its next retry. Call it with c.mu held.
func (c *CertificateService) fail(hostname string, r *certificateRequest, expires *time.Time, err error) {
	r.delay = min(max(2*r.delay, firstRetry), lastRetry)
	next := c.now().Add(r.delay).UTC()
	r.cert = domain.Certificate{Status: domain.CertificateFailed, ExpiresAt: expires, Error: err.Error(), NextRetryAt: &next}
	c.notify(hostname, err)
	due := c.after(r.delay)
	go func() {
		<-due
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.hosts[hostname] != r {
			return // removed, off, on none, or retried meanwhile
		}
		r.cert = domain.Certificate{Status: domain.CertificatePending, ExpiresAt: r.cert.ExpiresAt}
		go c.obtain(context.Background(), hostname, r)
	}()
}

// notify records the Notification of hostname's failed Certificate; each
// retry that fails calls it, and the hourly limit keeps that to one an
// hour.
func (c *CertificateService) notify(hostname string, failure error) {
	if c.notifications == nil {
		return
	}
	ctx := context.Background()
	apps, err := c.apps.ListApps(ctx)
	if err != nil {
		c.log.Error("no notification of a failed certificate", "domain", hostname, "err", err)
		return
	}
	for _, app := range apps {
		if !slices.ContainsFunc(app.Domains, func(d domain.Domain) bool { return d.Hostname == hostname }) {
			continue
		}
		project, err := c.projects.GetProject(ctx, app.ProjectID)
		if err != nil {
			project.Name = app.ProjectID
		}
		subject := domain.NotificationSubject{ID: hostname, Name: hostname, ProjectID: app.ProjectID, ProjectName: project.Name, AppID: app.ID}
		message := fmt.Sprintf("%s of %s in %s can't get its Certificate: %v", hostname, app.Name, project.Name, failure)
		if err := c.notifications.Notify(ctx, domain.NotificationCertificateFailed, subject, message); err != nil {
			c.log.Error("notify of a failed certificate", "domain", hostname, "err", err)
		}
		return
	}
}

// CheckExpiry, run daily, reads each issued Certificate as held now:
// autocert renews it in the background and reports a failed renewal to
// no one. A Certificate near expiry turns its Domain failed, and is
// retried as a failed request is.
func (c *CertificateService) CheckExpiry(ctx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for hostname, r := range c.hosts {
		if r.cert.Status != domain.CertificateIssued {
			continue
		}
		expires, ok := c.certs.Held(ctx, hostname, r.authority)
		if !ok {
			expires = *r.cert.ExpiresAt
		}
		if expires.Sub(c.now()) <= nearExpiry {
			c.failNearExpiry(hostname, r, expires)
		} else {
			r.cert = issued(expires)
		}
	}
}

func issued(expires time.Time) domain.Certificate {
	expires = expires.UTC()
	return domain.Certificate{Status: domain.CertificateIssued, ExpiresAt: &expires}
}

// Lookup is the authority whose issued Certificate the HTTPS listener
// serves for hostname, and false when it serves none: hostname is
// unknown, off or on none, or its Certificate isn't issued yet. While a
// Domain switches authority, that is the previous authority's until the
// new one's is issued, and its own while one near expiry is renewed.
func (c *CertificateService) Lookup(hostname string) (authority domain.CertificateAuthority, issued bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r, ok := c.hosts[hostname]; ok && r.served != domain.AuthorityNone {
		return r.served, true
	}
	return domain.AuthorityNone, false
}

// Requested is the authority hostname gets its Certificate from,
// AuthorityNone when it is to get none (it is unknown, off or on none):
// only that authority may request it and answer its challenge.
func (c *CertificateService) Requested(hostname string) domain.CertificateAuthority {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r, ok := c.hosts[hostname]; ok {
		return r.authority
	}
	return domain.AuthorityNone
}

// fill sets how each of app's Domains' Certificate stands.
func (c *CertificateService) fill(app *domain.App) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, d := range app.Domains {
		if r, ok := c.hosts[d.Hostname]; ok {
			app.Domains[i].Certificate = r.cert
		} else {
			app.Domains[i].Certificate = domain.Certificate{Status: domain.CertificateNone}
		}
	}
}
