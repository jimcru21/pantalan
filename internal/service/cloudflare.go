package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
)

// CloudflareService checks, saves, replaces and removes the Cloudflare
// Connection. Its token stays on Pantalan's Node (ADR 0015).
type CloudflareService struct {
	apps       AppRepository
	store      CloudflareConnections
	cloudflare Cloudflare
	dns        *DNSService
}

func NewCloudflareService(apps AppRepository, store CloudflareConnections, cloudflare Cloudflare, dns *DNSService) *CloudflareService {
	return &CloudflareService{apps: apps, store: store, cloudflare: cloudflare, dns: dns}
}

// Check asks Cloudflare what token can do, and saves nothing.
func (s *CloudflareService) Check(ctx context.Context, token string) (domain.CloudflareConnection, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return domain.CloudflareConnection{}, domain.InvalidField("token", "Paste a Cloudflare API token.")
	}
	return s.cloudflare.CheckToken(ctx, token)
}

// Save checks token and makes it the Cloudflare Connection, replacing
// the one there was, then has the DNS records of the Domains already
// there kept as for an added one (see DNSService.KeepAll). A token
// without DNS Edit is refused: it could keep no record.
func (s *CloudflareService) Save(ctx context.Context, token string) (domain.CloudflareConnection, error) {
	c, err := s.Check(ctx, token)
	if err != nil {
		return c, err
	}
	if slices.Contains(c.MissingPermissions, domain.CloudflareDNSEdit) {
		return domain.CloudflareConnection{}, domain.InvalidField("token", "The token lacks DNS Edit: give it Zone, DNS, Edit in Cloudflare.")
	}
	if err := s.store.SaveCloudflareConnection(ctx, c); err != nil {
		return c, err
	}
	return c, s.dns.KeepAll(ctx)
}

// Get answers the Cloudflare Connection, and false when there is none.
func (s *CloudflareService) Get(ctx context.Context) (domain.CloudflareConnection, bool, error) {
	c, err := s.store.CloudflareConnection(ctx)
	if errors.Is(err, domain.ErrNotFound) {
		return c, false, nil
	}
	return c, err == nil, err
}

// Remove removes the Cloudflare Connection, if there is one, leaving
// every DNS record as it is and every Domain's to the Admin.
func (s *CloudflareService) Remove(ctx context.Context) error {
	if err := s.store.DeleteCloudflareConnection(ctx); err != nil {
		return err
	}
	s.dns.Forget()
	return nil
}

// Dependents are the hostnames, sorted, of the Domains that depend on
// the Connection: those whose DNS record Pantalan keeps through it, and
// those on Cloudflare Origin CA, whose renewal needs it.
func (s *CloudflareService) Dependents(ctx context.Context) ([]string, error) {
	apps, err := s.apps.ListApps(ctx)
	if err != nil {
		return nil, fmt.Errorf("list apps: %w", err)
	}
	hostnames := []string{}
	for _, app := range apps {
		for _, d := range app.Domains {
			if s.dns.manages(d.Hostname) || d.CertificateAuthority == domain.AuthorityCloudflareOriginCA {
				hostnames = append(hostnames, d.Hostname)
			}
		}
	}
	slices.Sort(hostnames)
	return hostnames, nil
}
