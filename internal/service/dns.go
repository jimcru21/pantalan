package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// recoverDNSTimeout bounds how long startup waits on Cloudflare to read
// the Domains' DNS records.
const recoverDNSTimeout = 30 * time.Second

// DNSService keeps the DNS record of each Domain in a zone the Cloudflare
// Connection sees: an A record pointing at the Public IP of the Domain's
// App Node, marked as managed by Pantalan, and proxied through
// Cloudflare on Cloudflare Origin CA only. It creates or
// adopts the record when the Domain is added and deletes it when the
// Domain is removed, and never changes or deletes a record without the
// marker. Which Domains' records it keeps is held in memory only:
// Recover rebuilds it at startup from Cloudflare.
type DNSService struct {
	apps        AppRepository
	projects    ProjectRepository
	connections CloudflareConnections
	cloudflare  Cloudflare
	nodes       *NodeService
	firstNodeIP func() string
	log         *slog.Logger

	writing sync.Mutex // one Domain's records changed at a time
	mu      sync.Mutex
	// managed is the hostnames of the Domains whose record Pantalan keeps.
	managed map[string]bool
}

type DNSDeps struct {
	Apps        AppRepository
	Projects    ProjectRepository
	Connections CloudflareConnections
	Cloudflare  Cloudflare
	// Nodes read an added App Node's Public IP; FirstNodeIP is the first
	// Node's, "" while unknown.
	Nodes       *NodeService
	FirstNodeIP func() string
	Log         *slog.Logger
}

func NewDNSService(deps DNSDeps) *DNSService {
	return &DNSService{apps: deps.Apps, projects: deps.Projects, connections: deps.Connections, cloudflare: deps.Cloudflare,
		nodes: deps.Nodes, firstNodeIP: deps.FirstNodeIP, log: deps.Log, managed: map[string]bool{}}
}

// Recover reads, at startup, which Domains' records Pantalan keeps: those
// with a marked A record. Call it once, before the handlers run.
func (s *DNSService) Recover(ctx context.Context) error {
	apps, err := s.apps.ListApps(ctx)
	if err != nil {
		return fmt.Errorf("list apps: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, recoverDNSTimeout)
	defer cancel()
	for _, app := range apps {
		for _, d := range app.Domains {
			conn, zone, ok, err := s.zone(ctx, d.Hostname)
			if !ok || err != nil {
				continue
			}
			records, err := s.cloudflare.Records(ctx, conn.Token, zone.ID, d.Hostname)
			if err != nil {
				s.log.Warn("read a Domain's DNS records", "hostname", d.Hostname, "err", err)
				continue
			}
			for _, r := range records {
				if r.Managed && r.Type == "A" {
					s.set(d.Hostname, true)
				}
			}
		}
	}
	return nil
}

// Keep points the A record of Domain hostname, of the Project with ID
// projectID, at its App Node's Public IP when its zone is one the
// Connection sees: it creates the record, or adopts one already pointing
// there by marking it. A Domain whose hostname has another A, AAAA or
// CNAME record is left to the Admin. A failure is logged, and leaves the
// Domain's record to the Admin.
//
// shortcut: Keep waits on Cloudflare, so adding a Domain does too; make
// it a background retry with the failed DNS record state.
func (s *DNSService) Keep(ctx context.Context, projectID, hostname string) {
	s.writing.Lock()
	defer s.writing.Unlock()
	managed, err := s.keep(ctx, projectID, hostname)
	if err != nil {
		s.log.Warn("keep a Domain's DNS record", "hostname", hostname, "err", err)
	}
	s.set(hostname, managed)
}

func (s *DNSService) keep(ctx context.Context, projectID, hostname string) (bool, error) {
	conn, zone, ok, err := s.zone(ctx, hostname)
	if !ok || err != nil {
		return false, err
	}
	ip := s.publicIP(ctx, projectID)
	if ip == "" {
		return false, errors.New("its App Node's Public IP is unknown")
	}
	proxied, err := s.proxied(ctx, hostname)
	if err != nil {
		return false, err
	}
	records, err := s.cloudflare.Records(ctx, conn.Token, zone.ID, hostname)
	if err != nil {
		return false, err
	}
	id, inSync := "", false
	for _, r := range records {
		if r.Type != "A" || !r.Managed && r.Content != ip {
			return false, nil // a conflict
		}
		id = cmp.Or(id, r.ID)
		inSync = inSync || r.Managed && r.Content == ip && r.Proxied == proxied
	}
	if inSync {
		return true, nil
	}
	if err := s.cloudflare.WriteRecord(ctx, conn.Token, zone.ID, id, hostname, ip, proxied); err != nil {
		return false, err
	}
	return true, nil
}

// Switch points the record Pantalan keeps of each of the Domains of the
// Project with ID projectID, moved there from another App Node, at the
// Public IP of its App Node now, as Keep does. A Domain whose record it
// doesn't keep is left as it is.
func (s *DNSService) Switch(ctx context.Context, projectID string, domains []domain.Domain) {
	for _, d := range domains {
		s.mu.Lock()
		managed := s.managed[d.Hostname]
		s.mu.Unlock()
		if managed {
			s.Keep(ctx, projectID, d.Hostname)
		}
	}
}

// Drop deletes the marked records of Domain hostname, removed, and no
// other. A failure is logged.
func (s *DNSService) Drop(ctx context.Context, hostname string) {
	s.writing.Lock()
	defer s.writing.Unlock()
	s.set(hostname, false)
	if err := s.drop(ctx, hostname); err != nil {
		s.log.Warn("delete a removed Domain's DNS record", "hostname", hostname, "err", err)
	}
}

func (s *DNSService) drop(ctx context.Context, hostname string) error {
	conn, zone, ok, err := s.zone(ctx, hostname)
	if !ok || err != nil {
		return err
	}
	records, err := s.cloudflare.Records(ctx, conn.Token, zone.ID, hostname)
	if err != nil {
		return err
	}
	for _, r := range records {
		if r.Managed {
			if err := s.cloudflare.DeleteRecord(ctx, conn.Token, zone.ID, r.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// proxied reports whether Domain hostname's record goes through
// Cloudflare's proxy: it does on Cloudflare Origin CA, whose Certificate
// only Cloudflare trusts, and on no other authority.
func (s *DNSService) proxied(ctx context.Context, hostname string) (bool, error) {
	apps, err := s.apps.ListApps(ctx)
	if err != nil {
		return false, err
	}
	for _, app := range apps {
		if d, ok := domain.FindDomain(app.Domains, hostname); ok {
			return d.CertificateAuthority == domain.AuthorityCloudflareOriginCA, nil
		}
	}
	return false, nil
}

// CheckOriginCA refuses Cloudflare Origin CA for Domain hostname unless
// the Cloudflare Connection sees its zone and its token has SSL and
// Certificates Edit.
func (s *DNSService) CheckOriginCA(ctx context.Context, hostname string) error {
	conn, _, ok, err := s.zone(ctx, hostname)
	switch {
	case err != nil:
		return err
	case !ok:
		return domain.InvalidField("certificate_authority", fmt.Sprintf("Cloudflare Origin CA needs a Cloudflare Connection that sees the zone of %s", hostname))
	case slices.Contains(conn.MissingPermissions, domain.CloudflareSSLEdit):
		return domain.InvalidField("certificate_authority", "Cloudflare Origin CA needs the Cloudflare token to have SSL and Certificates Edit")
	}
	return nil
}

// manages reports whether Pantalan keeps Domain hostname's record.
func (s *DNSService) manages(hostname string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.managed[hostname]
}

// zone is the Cloudflare Connection and the zone of its that hostname is
// in; false when there is no Connection or it sees no such zone.
func (s *DNSService) zone(ctx context.Context, hostname string) (domain.CloudflareConnection, domain.CloudflareZone, bool, error) {
	conn, err := s.connections.CloudflareConnection(ctx)
	if errors.Is(err, domain.ErrNotFound) {
		return conn, domain.CloudflareZone{}, false, nil
	} else if err != nil {
		return conn, domain.CloudflareZone{}, false, err
	}
	zone, ok := conn.Zone(hostname)
	return conn, zone, ok, nil
}

// publicIP is the Public IP of the App Node of the Project with ID id,
// "" while it is unknown.
func (s *DNSService) publicIP(ctx context.Context, id string) string {
	node := projectNode(ctx, s.projects, id)
	if domain.IsFirstNode(node) {
		if s.firstNodeIP == nil {
			return ""
		}
		return s.firstNodeIP()
	}
	n, err := s.nodes.Get(ctx, node)
	if err != nil {
		return ""
	}
	_, read := s.nodes.Status(ctx, n)
	return cmp.Or(n.PublicIPOverride, read.PublicIP)
}

func (s *DNSService) set(hostname string, managed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if managed {
		s.managed[hostname] = true
	} else {
		delete(s.managed, hostname)
	}
}

// fill sets who keeps each of app's Domains' DNS record.
func (s *DNSService) fill(app *domain.App) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, d := range app.Domains {
		app.Domains[i].DNSRecord = domain.DNSRecord{Status: domain.DNSRecordManual}
		if s.managed[d.Hostname] {
			app.Domains[i].DNSRecord.Status = domain.DNSRecordManaged
		}
	}
}
