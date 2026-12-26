package service

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

const (
	RecoveryDNSCreate   = "create"
	RecoveryDNSUpdate   = "update"
	RecoveryDNSConflict = "conflict"
)

// RecoveryDNSPlan is the exact DNS change an Admin can review, or the
// independent action still required. It never contains provider credentials.
type RecoveryDNSPlan struct {
	Hostname      string                      `json:"hostname"`
	NodeID        string                      `json:"node_id"`
	PublicIP      string                      `json:"public_ip"`
	ReplacementIP string                      `json:"replacement_ip,omitempty"`
	Authority     domain.CertificateAuthority `json:"authority"`
	Proxied       bool                        `json:"proxied"`
	ZoneID        string                      `json:"zone_id,omitempty"`
	ZoneName      string                      `json:"zone_name,omitempty"`
	Records       []RecoveryDNSRecord         `json:"records"`
	Addresses     []string                    `json:"addresses,omitempty"`
	Manual        bool                        `json:"manual"`
	Action        string                      `json:"action"`
	RecordID      string                      `json:"record_id,omitempty"`
	Reconciled    bool                        `json:"reconciled"`
	Conflict      string                      `json:"conflict,omitempty"`
	Token         string                      `json:"token"`
}

// RecoveryDNSRecord identifies a relevant Cloudflare record and revision.
type RecoveryDNSRecord struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Content    string `json:"content"`
	Proxied    bool   `json:"proxied"`
	ModifiedOn string `json:"modified_on"`
	Managed    bool   `json:"managed"`
}

// ReviewRecoveryDomain reads DNS without adopting, replacing or changing it.
// A review before local IP confirmation is informative, not actionable.
func (s *DNSService) ReviewRecoveryDomain(ctx context.Context, node string, d domain.Domain, confirmedIP string) (RecoveryDNSPlan, error) {
	p, _, err := s.recoveryDNSPlan(ctx, node, d, confirmedIP)
	return p, err
}

func (s *DNSService) recoveryDNSPlan(ctx context.Context, node string, d domain.Domain, confirmedIP string) (RecoveryDNSPlan, domain.CloudflareConnection, error) {
	p := RecoveryDNSPlan{
		Hostname: d.Hostname, NodeID: node, ReplacementIP: confirmedIP, Authority: d.CertificateAuthority,
		Proxied: isOriginCA(d), Records: []RecoveryDNSRecord{},
	}
	conn, zone, found, err := s.zone(ctx, d.Hostname)
	if err != nil {
		return p, conn, err
	}
	if domain.IsFirstNode(node) && confirmedIP != "" {
		p.PublicIP = confirmedIP
	} else {
		p.PublicIP = s.appNodes.PublicIP(ctx, node)
	}
	p.Manual = !found || d.ManualDNSRecord
	if found {
		p.ZoneID, p.ZoneName = zone.ID, zone.Name
		records, err := s.cloudflare.Records(ctx, conn.Token, zone.ID, d.Hostname)
		if err != nil {
			return p, conn, err
		}
		slices.SortFunc(records, func(a, b CloudflareRecord) int { return cmp.Compare(a.ID, b.ID) })
		for _, r := range records {
			p.Records = append(p.Records, RecoveryDNSRecord(r))
		}
		p.planCloudflareDNS()
	} else {
		p.Action = "manual"
		if p.Proxied {
			p.Conflict = "verify the proxied origin through a Cloudflare Connection that sees this zone"
		} else {
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", d.Hostname+".")
			var dnsErr *net.DNSError
			if err != nil && !(errors.As(err, &dnsErr) && dnsErr.IsNotFound) {
				return p, conn, err
			}
			p.planManualDNS(ips)
		}
	}
	if !recoveryIPv4(p.PublicIP) {
		p.Reconciled = false
		p.Action = "confirm_ip"
	}
	// Length-delimited JSON includes the exact sorted record set, zone and
	// owner, proxy and authority, and both the confirmed and target addresses.
	encoded, _ := json.Marshal(p)
	p.Token = fmt.Sprintf("%x", sha256.Sum256(encoded))
	return p, conn, nil
}

func (p *RecoveryDNSPlan) planManualDNS(ips []netip.Addr) {
	for _, ip := range ips {
		p.Addresses = append(p.Addresses, ip.Unmap().String())
	}
	slices.Sort(p.Addresses)
	p.Addresses = slices.Compact(p.Addresses)
	p.Reconciled = len(p.Addresses) == 1 && p.Addresses[0] == p.PublicIP
	if !p.Reconciled {
		p.Conflict = "set DNS to resolve only to the reviewed IPv4 address"
	}
}

func (p *RecoveryDNSPlan) planCloudflareDNS() {
	if p.Manual {
		p.Action = "manual"
	} else {
		p.Action = "none"
	}
	if len(p.Records) == 1 {
		r := p.Records[0]
		if r.Type == "A" && r.Content == p.PublicIP && r.Proxied == p.Proxied {
			p.Reconciled = true // Leave correctly configured records alone, even if unmarked.
			return
		}
		if !p.Manual && r.Type == "A" && r.Managed && r.ID != "" {
			p.Action, p.RecordID = RecoveryDNSUpdate, r.ID
			return
		}
	}
	if !p.Manual && len(p.Records) == 0 {
		p.Action = RecoveryDNSCreate
		return
	}
	if !p.Manual {
		p.Action = RecoveryDNSConflict
	}
	p.Conflict = "adjust the current DNS records independently; recovery never replaces conflicting records"
}

func recoveryIPv4(ip string) bool {
	addr, err := netip.ParseAddr(ip)
	return err == nil && addr.Is4()
}

// ApplyRecoveryDomain accepts only an unchanged review and never replaces
// conflicting records. A successful result contains the reconciled token.
func (s *DNSService) ApplyRecoveryDomain(ctx context.Context, node string, d domain.Domain, confirmedIP, token string) (RecoveryDNSPlan, error) {
	if !s.recoveryMode {
		return RecoveryDNSPlan{}, domain.ConflictingField("dns", "this action is only available in Recovery Mode")
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	p, conn, err := s.recoveryDNSPlan(ctx, node, d, confirmedIP)
	if err != nil {
		return p, err
	}
	if err := p.checkApproval(token); err != nil {
		return p, err
	}
	if !p.Reconciled {
		if p.Action != RecoveryDNSCreate && p.Action != RecoveryDNSUpdate {
			return p, domain.ConflictingField("dns", p.Conflict)
		}
		if p.Action == RecoveryDNSCreate {
			err = s.cloudflare.WriteRecord(ctx, conn.Token, p.ZoneID, "", p.Hostname, p.PublicIP, p.Proxied)
		} else {
			err = s.updateRecoveryRecord(ctx, conn.Token, p)
		}
		if err != nil {
			return p, err
		}
		written, _, err := s.recoveryDNSPlan(ctx, node, d, confirmedIP)
		if err != nil {
			return written, err
		}
		if !written.Reconciled || written.ZoneID != p.ZoneID || written.PublicIP != p.PublicIP || written.Manual ||
			!written.Records[0].Managed || p.RecordID != "" && written.Records[0].ID != p.RecordID {
			return written, domain.ConflictingField("dns", "the DNS records changed during apply; review them again")
		}
		p = written
	}
	if !p.Manual && p.Records[0].Managed {
		s.set(d.Hostname, &domain.DNSRecord{Status: domain.DNSRecordManaged})
	}
	return p, nil
}

func (s *DNSService) updateRecoveryRecord(ctx context.Context, token string, p RecoveryDNSPlan) error {
	record, err := s.cloudflare.ZoneRecord(ctx, token, p.ZoneID, p.RecordID)
	if err != nil {
		return err
	}
	before := p.Records[0]
	if record.ID != before.ID || record.Name != p.Hostname || record.Type != "A" ||
		!record.Kept || record.Content != before.Content || record.Proxied != before.Proxied {
		return domain.ConflictingField("dns", "the DNS record changed during apply; review it again")
	}
	record.Content, record.Proxied = p.PublicIP, p.Proxied
	record.Kept = false // Preserve the existing marker instead of clearing it.
	_, err = s.cloudflare.UpdateZoneRecord(ctx, token, p.ZoneID, record)
	return err
}

func (p RecoveryDNSPlan) checkApproval(token string) error {
	switch {
	case !recoveryIPv4(p.ReplacementIP) || !recoveryIPv4(p.PublicIP):
		return domain.ConflictingField("public_ip", "confirm the replacement Public IPv4 and make sure the App Node's Public IPv4 is known")
	case token == "" || token != p.Token:
		return domain.ConflictingField("dns_token", "the DNS review is stale; review the current records again")
	}
	return nil
}

// CheckRecoveryDNS rechecks the approved, reconciled DNS before a Certificate action.
func (s *DNSService) CheckRecoveryDNS(ctx context.Context, node string, d domain.Domain, confirmedIP, token string) error {
	p, err := s.ReviewRecoveryDomain(ctx, node, d, confirmedIP)
	if err != nil {
		return err
	}
	if err := p.checkApproval(token); err != nil {
		return err
	}
	if !p.Reconciled {
		return domain.ConflictingField("dns", "reconcile the reviewed DNS records first")
	}
	return nil
}

// RecoveryCertificate describes a Certificate on its owner without moving key material.
type RecoveryCertificate struct {
	Hostname  string                      `json:"hostname"`
	NodeID    string                      `json:"node_id"`
	Authority domain.CertificateAuthority `json:"authority"`
	Held      bool                        `json:"held"`
	Expired   bool                        `json:"expired"`
	ExpiresAt *time.Time                  `json:"expires_at,omitempty"`
}

// ReviewRecoveryCertificate reads Certificate presence and expiry on its owner.
func (c *CertificateService) ReviewRecoveryCertificate(ctx context.Context, node string, d domain.Domain) (RecoveryCertificate, error) {
	p := RecoveryCertificate{Hostname: d.Hostname, NodeID: node, Authority: d.CertificateAuthority}
	if d.CertificateAuthority == domain.AuthorityNone {
		return p, nil
	}
	certs := c.certificatesOn(node)
	if certs == nil {
		return p, ErrNotConnected
	}
	return c.readRecoveryCertificate(ctx, certs, p)
}

func (c *CertificateService) readRecoveryCertificate(ctx context.Context, certs Certificates, p RecoveryCertificate) (RecoveryCertificate, error) {
	expires, held, err := certs.Held(ctx, p.Hostname, p.Authority)
	if err == nil && held {
		expires = expires.UTC()
		p.Held, p.Expired, p.ExpiresAt = true, !expires.After(c.now()), &expires
	}
	return p, err
}

// UseRecoveryCertificate adopts a usable held Certificate without obtaining
// one. The caller must enforce the durable recovery authorization first.
func (c *CertificateService) UseRecoveryCertificate(ctx context.Context, node string, d domain.Domain, dashboard bool) (RecoveryCertificate, error) {
	return c.recoverCertificate(ctx, node, d, dashboard, false)
}

// ReissueRecoveryCertificate obtains a missing or expired Certificate once,
// on its owner. The caller must first check activation, placement, confirmed
// IPv4 and the approved DNS reconciliation. No retries or callbacks are armed.
func (c *CertificateService) ReissueRecoveryCertificate(ctx context.Context, node string, d domain.Domain) (RecoveryCertificate, error) {
	return c.recoverCertificate(ctx, node, d, false, true)
}

func (c *CertificateService) recoverCertificate(ctx context.Context, node string, d domain.Domain, dashboard, reissue bool) (RecoveryCertificate, error) {
	p := RecoveryCertificate{Hostname: d.Hostname, NodeID: node, Authority: d.CertificateAuthority}
	if !c.recoveryMode || !d.GetsCertificate() {
		return p, domain.ConflictingField("certificate", "this Domain does not get a Certificate in Recovery Mode")
	}
	c.mu.Lock()
	start, done := c.queue(d.Hostname)
	c.mu.Unlock()
	start()
	defer done()
	if err := ctx.Err(); err != nil {
		return p, err
	}
	certs := c.certificatesOn(node)
	if certs == nil {
		return p, ErrNotConnected
	}
	p, err := c.readRecoveryCertificate(ctx, certs, p)
	if err != nil {
		return p, err
	}
	r := &certificateRequest{node: node, authority: d.CertificateAuthority, served: domain.AuthorityNone, gone: make(chan struct{})}
	if !p.Held || p.Expired {
		if !reissue {
			return p, domain.ConflictingField("certificate", "the owner has no usable Certificate")
		}
		if c.noHTTPS != nil && domain.IsFirstNode(node) {
			return p, fmt.Errorf("Pantalan isn't serving HTTPS: %w", c.noHTTPS)
		}
		// Temporarily authorize only this hostname's challenge on its owner.
		r.cert.Status = domain.CertificatePending
		c.mu.Lock()
		c.replace(d.Hostname, r)
		c.mu.Unlock()
		var expires time.Time
		if isOriginCA(d) {
			expires, err = c.installOrigin(ctx, context.WithoutCancel(ctx), certs, d.Hostname)
		} else {
			expires, err = certs.Obtain(ctx, d.Hostname, d.CertificateAuthority)
		}
		if err == nil && !expires.After(c.now()) {
			err = errors.New("the obtained Certificate is already expired")
		}
		if err != nil {
			c.mu.Lock()
			c.replace(d.Hostname, nil)
			c.mu.Unlock()
			return p, err
		}
		expires = expires.UTC()
		p.Held, p.Expired, p.ExpiresAt = true, false, &expires
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if dashboard {
		c.dashboard = d.Hostname
	}
	r.cert, r.served = issued(*p.ExpiresAt), r.authority
	c.replace(d.Hostname, r)
	return p, nil
}
