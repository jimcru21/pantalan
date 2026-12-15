package service

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/pantalan/pantalan/internal/domain"
)

// DashboardDomain is how the Dashboard Domain stands.
type DashboardDomain struct {
	// Hostname is "" when none is set.
	Hostname string
	// Certificate is its Certificate's; none when no Dashboard Domain is
	// set.
	Certificate domain.Certificate
	// Stranded are the GitHub Connections whose webhook URL is on a
	// hostname the Dashboard Domain had and has no longer: they get no
	// pushes until moved.
	Stranded []domain.GitHubConnection
}

// DashboardDomainService sets, changes and removes the Dashboard Domain,
// which the first Node's proxy serves the Dashboard at, over HTTPS only,
// with a Let's Encrypt Certificate. Changes apply at once.
type DashboardDomainService struct {
	settings DashboardDomainSettings
	conns    GitHubConnections
	certs    *CertificateService
	router   Router // the first Node's proxy

	mu sync.Mutex // one change at a time
}

func NewDashboardDomainService(settings DashboardDomainSettings, conns GitHubConnections, certs *CertificateService, router Router) *DashboardDomainService {
	return &DashboardDomainService{settings: settings, conns: conns, certs: certs, router: router}
}

// Recover serves the Dashboard Domain at startup and takes up its
// Certificate: one held is issued, one missing requested. Call it once,
// before the listeners run.
func (s *DashboardDomainService) Recover(ctx context.Context) error {
	hostname, err := s.settings.DashboardDomain(ctx)
	if err != nil || hostname == "" {
		return err
	}
	s.serve(ctx, hostname)
	return nil
}

func (s *DashboardDomainService) serve(ctx context.Context, hostname string) {
	s.certs.TrackDashboard(ctx, hostname)
	s.router.ServeDashboard(hostname)
}

// Get answers how the Dashboard Domain stands.
func (s *DashboardDomainService) Get(ctx context.Context) (DashboardDomain, error) {
	hostname, err := s.settings.DashboardDomain(ctx)
	if err != nil {
		return DashboardDomain{}, err
	}
	former, err := s.settings.FormerDashboardDomains(ctx)
	if err != nil {
		return DashboardDomain{}, err
	}
	conns, err := s.conns.ListGitHubConnections(ctx)
	if err != nil {
		return DashboardDomain{}, err
	}
	d := DashboardDomain{Hostname: hostname, Certificate: s.certs.DashboardCertificate(hostname), Stranded: []domain.GitHubConnection{}}
	for _, c := range conns {
		// The host with its port: on the Dashboard listener's port, a
		// former hostname still gets its pushes.
		u, err := url.Parse(c.WebhookURL)
		if err == nil && slices.ContainsFunc(former, func(f string) bool { return strings.EqualFold(f, u.Host) }) {
			d.Stranded = append(d.Stranded, c)
		}
	}
	return d, nil
}

// Set makes hostname, lowercased, the Dashboard Domain. It is refused
// when an App has it. A hostname it had before stops being served at
// once, and its Certificate files are deleted.
func (s *DashboardDomainService) Set(ctx context.Context, hostname string) (DashboardDomain, error) {
	hostname = strings.ToLower(strings.TrimSpace(hostname))
	if err := domain.ValidateHostname(hostname); err != nil {
		return DashboardDomain{}, err
	}
	return s.change(ctx, hostname)
}

// Remove removes the Dashboard Domain: it stops being served at once,
// and its Certificate files are deleted.
func (s *DashboardDomainService) Remove(ctx context.Context) (DashboardDomain, error) {
	return s.change(ctx, "")
}

func (s *DashboardDomainService) change(ctx context.Context, hostname string) (DashboardDomain, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	before, err := s.settings.DashboardDomain(ctx)
	if err != nil {
		return DashboardDomain{}, err
	}
	if hostname != before {
		if err := s.settings.SetDashboardDomain(ctx, hostname); err != nil {
			return DashboardDomain{}, err
		}
		if before != "" {
			s.router.RemoveRoute(before)
		}
		if hostname != "" {
			s.serve(ctx, hostname)
		}
		// Last: the new hostname is served even when the old one's
		// Certificate files can't be deleted.
		if before != "" {
			if err := s.certs.DropDashboard(ctx, before); err != nil {
				return DashboardDomain{}, err
			}
		}
	}
	return s.Get(ctx)
}

// RetryCertificate requests the Dashboard Domain's failed Certificate
// again at once, its retries starting over.
func (s *DashboardDomainService) RetryCertificate(ctx context.Context) (DashboardDomain, error) {
	hostname, err := s.settings.DashboardDomain(ctx)
	if err != nil {
		return DashboardDomain{}, err
	}
	if hostname == "" {
		return DashboardDomain{}, fmt.Errorf("the Dashboard Domain: %w", domain.ErrNotFound)
	}
	s.certs.TrackDashboard(ctx, hostname)
	return s.Get(ctx)
}
