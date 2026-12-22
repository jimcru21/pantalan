package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/pantalan/pantalan/internal/domain"
)

// CloudflareService checks, saves, replaces and removes the Cloudflare
// Connection, and changes the DNS records of the Zones it sees. Its token stays on Pantalan's Node (ADR 0015).
type CloudflareService struct {
	apps       AppRepository
	store      CloudflareConnections
	cloudflare Cloudflare
	dns        *DNSService
	mutating   sync.Mutex // Refresh must not restore a token that was replaced or removed.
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
	s.mutating.Lock()
	defer s.mutating.Unlock()
	return s.save(ctx, token)
}

// Refresh discovers zones again using the saved token.
func (s *CloudflareService) Refresh(ctx context.Context) (domain.CloudflareConnection, error) {
	s.mutating.Lock()
	defer s.mutating.Unlock()
	c, err := s.store.CloudflareConnection(ctx)
	if err != nil {
		return c, err
	}
	return s.save(ctx, c.Token)
}

func (s *CloudflareService) save(ctx context.Context, token string) (domain.CloudflareConnection, error) {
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
	s.mutating.Lock()
	defer s.mutating.Unlock()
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

// ZoneRecords are every DNS record of the Zone named zone, read from
// Cloudflare (ADR 0016). It returns domain.ErrNotFound when there is no
// Cloudflare Connection or it sees no such Zone.
func (s *CloudflareService) ZoneRecords(ctx context.Context, zone string) ([]domain.ZoneRecord, error) {
	c, z, err := s.zone(ctx, zone)
	if err != nil {
		return nil, err
	}
	records, err := s.cloudflare.ZoneRecords(ctx, c.Token, z.ID)
	for i := range records {
		records[i].Editable = slices.Contains(domain.EditableRecordTypes, records[i].Type)
	}
	return records, err
}

// CreateZoneRecord adds r to the Zone named zone, and has the Domain it
// is for, if any, kept again (see DNSService.EditRecords).
func (s *CloudflareService) CreateZoneRecord(ctx context.Context, zone string, r domain.ZoneRecord) (domain.ZoneRecord, error) {
	c, z, err := s.zone(ctx, zone)
	if err != nil {
		return domain.ZoneRecord{}, err
	}
	if err := domain.ValidateZoneRecord(z.Name, &r); err != nil {
		return domain.ZoneRecord{}, err
	}
	var made domain.ZoneRecord
	err = s.dns.EditRecords(ctx, func() (string, []string, error) {
		made, err = s.cloudflare.CreateZoneRecord(ctx, c.Token, z.ID, r)
		return "", addressNames(r), err
	})
	made.Editable = true
	return made, err
}

// UpdateZoneRecord changes the record of the Zone named zone with ID id
// to r. Changing the A record Pantalan keeps for a Domain sets that
// Domain's record by hand (ADR 0016); see DNSService.EditRecords.
func (s *CloudflareService) UpdateZoneRecord(ctx context.Context, zone, id string, r domain.ZoneRecord) (domain.ZoneRecord, error) {
	c, z, err := s.zone(ctx, zone)
	if err != nil {
		return domain.ZoneRecord{}, err
	}
	if err := domain.ValidateZoneRecord(z.Name, &r); err != nil {
		return domain.ZoneRecord{}, err
	}
	var changed domain.ZoneRecord
	err = s.dns.EditRecords(ctx, func() (string, []string, error) {
		old, err := s.editable(ctx, c, z, id)
		if err != nil {
			return "", nil, err
		}
		r.ID, r.Kept = id, old.Kept
		changed, err = s.cloudflare.UpdateZoneRecord(ctx, c.Token, z.ID, r)
		return keptName(old), append(addressNames(old), addressNames(r)...), err
	})
	changed.Editable = true
	return changed, err
}

// DeleteZoneRecord deletes the record of the Zone named zone with ID id,
// settling the Domain it was for as UpdateZoneRecord does.
func (s *CloudflareService) DeleteZoneRecord(ctx context.Context, zone, id string) error {
	c, z, err := s.zone(ctx, zone)
	if err != nil {
		return err
	}
	return s.dns.EditRecords(ctx, func() (string, []string, error) {
		old, err := s.editable(ctx, c, z, id)
		if err != nil {
			return "", nil, err
		}
		return keptName(old), addressNames(old), s.cloudflare.DeleteRecord(ctx, c.Token, z.ID, id)
	})
}

// zone is the Cloudflare Connection and its Zone named name.
func (s *CloudflareService) zone(ctx context.Context, name string) (domain.CloudflareConnection, domain.CloudflareZone, error) {
	c, err := s.store.CloudflareConnection(ctx)
	if err != nil {
		return c, domain.CloudflareZone{}, err
	}
	for _, z := range c.Zones {
		if strings.EqualFold(z.Name, name) {
			return c, z, nil
		}
	}
	return c, domain.CloudflareZone{}, fmt.Errorf("zone %s: %w", name, domain.ErrNotFound)
}

// editable is the record of Zone z with ID id, refused unless Pantalan
// can change it.
func (s *CloudflareService) editable(ctx context.Context, c domain.CloudflareConnection, z domain.CloudflareZone, id string) (domain.ZoneRecord, error) {
	r, err := s.cloudflare.ZoneRecord(ctx, c.Token, z.ID, id)
	if err == nil && !slices.Contains(domain.EditableRecordTypes, r.Type) {
		err = fmt.Errorf("%w: Pantalan doesn't change %s records: change it in Cloudflare", domain.ErrInvalid, r.Type)
	}
	return r, err
}

// addressNames is r's name when it says where its name is (A, AAAA or
// CNAME), as a Domain's DNS record does.
func addressNames(r domain.ZoneRecord) []string {
	if domain.AddressRecordType(r.Type) {
		return []string{r.Name}
	}
	return nil
}

// keptName is the name of r when it is the A record Pantalan keeps for a
// Domain.
func keptName(r domain.ZoneRecord) string {
	if r.Kept {
		return r.Name
	}
	return ""
}
