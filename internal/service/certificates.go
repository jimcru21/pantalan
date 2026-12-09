package service

import (
	"context"
	"fmt"
	"log/slog"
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

// CertificateService gets each Domain that's on and has a Let's Encrypt
// authority its Certificate, whether or not its App is live, and keeps
// how each stands. That is held in memory only: Recover rebuilds it at
// startup from the Certificates held.
type CertificateService struct {
	apps  AppRepository
	certs Certificates
	log   *slog.Logger

	mu sync.Mutex
	// hosts is, by hostname, each Domain that is to get a Certificate.
	hosts map[string]*certificateRequest
}

// certificateRequest is one Domain's Certificate from one authority.
// Guarded by CertificateService.mu.
type certificateRequest struct {
	authority domain.CertificateAuthority
	cert      domain.Certificate
	// served is the authority whose issued Certificate the HTTPS listener
	// serves: authority once it is issued, the previous authority while
	// a switch waits for it, "" for none.
	served domain.CertificateAuthority
}

func NewCertificateService(apps AppRepository, certs Certificates, log *slog.Logger) *CertificateService {
	return &CertificateService{apps: apps, certs: certs, log: log, hosts: map[string]*certificateRequest{}}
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
// Encrypt authority is issued when its Certificate is held, or else
// requested in the background; Track never waits for that. Any other
// Domain gets no Certificate.
func (c *CertificateService) Track(ctx context.Context, d domain.Domain) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !d.Enabled || d.CertificateAuthority == domain.AuthorityNone {
		// Its files stay, for when it's back. Accepted limit (#113): a
		// Domain turned off after its Certificate was loaded may still
		// renew until the next restart, as autocert renews whatever it has
		// loaded and can't be told to stop.
		delete(c.hosts, d.Hostname)
		return
	}
	r := &certificateRequest{authority: d.CertificateAuthority}
	if previous, ok := c.hosts[d.Hostname]; ok {
		if previous.authority == r.authority {
			return
		}
		r.served = previous.served // a switch: HTTPS keeps working meanwhile
	}
	c.hosts[d.Hostname] = r
	if expires, ok := c.certs.Held(ctx, d.Hostname, r.authority); ok {
		r.cert, r.served = issued(expires), r.authority
		return
	}
	r.cert = domain.Certificate{Status: domain.CertificatePending}
	go c.obtain(context.WithoutCancel(ctx), d.Hostname, r)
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
		r.cert = domain.Certificate{Status: domain.CertificateFailed, Error: err.Error()}
		return
	}
	c.log.Info("certificate issued", "domain", hostname, "authority", r.authority, "expires", expires)
	r.cert, r.served = issued(expires), r.authority
}

func issued(expires time.Time) domain.Certificate {
	expires = expires.UTC()
	return domain.Certificate{Status: domain.CertificateIssued, ExpiresAt: &expires}
}

// Lookup is the authority whose issued Certificate the HTTPS listener
// serves for hostname, and false when it serves none: hostname is
// unknown, off or on none, or its Certificate isn't issued yet. While a
// Domain switches authority, that is the previous authority's until the
// new one's is issued.
func (c *CertificateService) Lookup(hostname string) (authority domain.CertificateAuthority, issued bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r, ok := c.hosts[hostname]; ok && r.served != "" {
		return r.served, true
	}
	return "", false
}

// Requested is the authority hostname gets its Certificate from, "" when
// it is to get none (it is unknown, off or on none): only that authority
// may request it and answer its challenges.
func (c *CertificateService) Requested(hostname string) domain.CertificateAuthority {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r, ok := c.hosts[hostname]; ok {
		return r.authority
	}
	return ""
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
