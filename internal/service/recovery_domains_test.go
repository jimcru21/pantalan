package service

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

type recoveryCloudflare struct {
	Cloudflare
	CloudflareConnections
	zoneID  string
	records []CloudflareRecord
	writes  int
}

func (f *recoveryCloudflare) CloudflareConnection(context.Context) (domain.CloudflareConnection, error) {
	return domain.CloudflareConnection{Zones: []domain.CloudflareZone{{ID: f.zoneID, Name: "example.com"}}}, nil
}

func (f *recoveryCloudflare) Records(context.Context, string, string, string) ([]CloudflareRecord, error) {
	return slices.Clone(f.records), nil
}

func (f *recoveryCloudflare) ZoneRecord(_ context.Context, _, _, id string) (domain.ZoneRecord, error) {
	for _, r := range f.records {
		if r.ID == id {
			return domain.ZoneRecord{ID: id, Name: "app.example.com", Type: r.Type, Content: r.Content, Proxied: r.Proxied, Kept: r.Managed, TTL: 120}, nil
		}
	}
	return domain.ZoneRecord{}, domain.ErrNotFound
}

func (f *recoveryCloudflare) UpdateZoneRecord(_ context.Context, _, _ string, record domain.ZoneRecord) (domain.ZoneRecord, error) {
	f.writes++
	if len(f.records) != 1 || f.records[0].ID != record.ID || record.Kept || record.TTL != 120 {
		return record, errors.New("unexpected DNS update or metadata change")
	}
	f.records[0].Content, f.records[0].Proxied, f.records[0].ModifiedOn = record.Content, record.Proxied, "written"
	return record, nil
}

func TestRecoveryDNSRejectsStalePlansAndConflicts(t *testing.T) {
	ctx, node, ip := t.Context(), domain.FirstNodeID, "192.0.2.2"
	d := domain.Domain{Hostname: "app.example.com", Enabled: true, CertificateAuthority: domain.AuthorityLetsEncrypt}
	f := &recoveryCloudflare{zoneID: "zone", records: []CloudflareRecord{{ID: "kept", Type: "A", Content: "192.0.2.1", Managed: true}}}
	s := NewDNSService(DNSDeps{RecoveryMode: true, Connections: f, Cloudflare: f})

	review := func() RecoveryDNSPlan {
		t.Helper()
		plan, err := s.ReviewRecoveryDomain(ctx, node, d, ip)
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}
	refused := func(dom domain.Domain, target, token string) {
		t.Helper()
		if _, err := s.ApplyRecoveryDomain(ctx, node, dom, target, token); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("apply = %v, want conflict", err)
		}
		if f.writes != 0 {
			t.Fatal("an unsafe review wrote DNS")
		}
	}

	plan := review()
	if plan.Action != "update" || plan.RecordID != "kept" || plan.PublicIP != ip || plan.Reconciled {
		t.Fatalf("review = %+v", plan)
	}
	changed := d
	changed.CertificateAuthority = domain.AuthorityLetsEncryptStaging // Same proxy policy, different authority.
	refused(changed, ip, plan.Token)
	changed.CertificateAuthority = domain.AuthorityCloudflareOriginCA
	refused(changed, ip, plan.Token)
	refused(d, "192.0.2.8", plan.Token)
	f.zoneID = "other-zone"
	refused(d, ip, plan.Token)
	f.zoneID = "zone"
	f.records[0].ModifiedOn = "new-revision"
	refused(d, ip, plan.Token)

	f.records = append(f.records, CloudflareRecord{ID: "foreign", Type: "AAAA", Content: "2001:db8::1"})
	conflict := review()
	if conflict.Action != "conflict" || conflict.Conflict == "" || len(conflict.Records) != 2 {
		t.Fatalf("conflict = %+v", conflict)
	}
	slices.Reverse(f.records)
	if token := review().Token; token != conflict.Token {
		t.Fatal("record order changed the review token")
	}
	refused(d, ip, conflict.Token)

	f.records = f.records[1:]
	before := review()
	applied, err := s.ApplyRecoveryDomain(ctx, node, d, ip, before.Token)
	if err != nil || f.writes != 1 || !applied.Reconciled || applied.Token == before.Token {
		t.Fatalf("apply = %+v, %v; writes %d", applied, err, f.writes)
	}
	if err := s.CheckRecoveryDNS(ctx, node, d, ip, applied.Token); err != nil {
		t.Fatal(err)
	}
	f.records[0].Content = "192.0.2.9"
	if err := s.CheckRecoveryDNS(ctx, node, d, ip, applied.Token); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("check changed DNS = %v, want conflict", err)
	}
}

func TestRecoveryDNSReconcilesOnlyTheReviewedIPv4(t *testing.T) {
	const confirmed = "192.0.2.2"
	mapped := netip.MustParseAddr("::ffff:192.0.2.2")
	for _, tc := range []struct {
		name      string
		resolved  []netip.Addr
		addresses []string
		match     bool
	}{
		{"mapped match", []netip.Addr{mapped, netip.MustParseAddr(confirmed)}, []string{confirmed}, true},
		{"different IPv4", []netip.Addr{netip.MustParseAddr("::ffff:192.0.2.3")}, []string{"192.0.2.3"}, false},
		{"extra IPv6", []netip.Addr{netip.MustParseAddr("2001:db8::1"), mapped}, []string{confirmed, "2001:db8::1"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := RecoveryDNSPlan{PublicIP: confirmed}
			plan.planManualDNS(tc.resolved)
			if plan.Reconciled != tc.match || !slices.Equal(plan.Addresses, tc.addresses) || (plan.Conflict == "") != tc.match {
				t.Fatalf("reconciled = %t, addresses = %v, conflict = %q", plan.Reconciled, plan.Addresses, plan.Conflict)
			}
		})
	}
}

func TestRecoveryDNSLeavesAlignedManualRecordsUntouched(t *testing.T) {
	ctx, node, ip := t.Context(), domain.FirstNodeID, "192.0.2.2"
	d := domain.Domain{Hostname: "dashboard.example.com", Enabled: true, CertificateAuthority: domain.AuthorityLetsEncrypt, ManualDNSRecord: true}
	f := &recoveryCloudflare{zoneID: "zone", records: []CloudflareRecord{{ID: "manual", Type: "A", Content: ip}}}
	s := NewDNSService(DNSDeps{RecoveryMode: true, Connections: f, Cloudflare: f})
	s.Keep(ctx, d.Hostname)
	s.Replace(ctx, d.Hostname)
	s.Drop(ctx, d.Hostname)
	if err := s.EditRecords(ctx, func() (string, []string, error) {
		t.Fatal("ordinary Zone edits bypassed recovery review")
		return "", nil, nil
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("edit = %v, want conflict", err)
	}
	plan, err := s.ReviewRecoveryDomain(ctx, node, d, ip)
	if err != nil || !plan.Manual || !plan.Reconciled {
		t.Fatalf("manual review = %+v, %v", plan, err)
	}
	if _, err := s.ApplyRecoveryDomain(ctx, node, d, ip, plan.Token); err != nil || f.writes != 0 || f.records[0].Managed {
		t.Fatalf("manual apply = %v; changed records: %+v", err, f.records)
	}
}

type recoveryCertificateOwner struct {
	NodeLink
	expires  time.Time
	issued   time.Time
	requests int
	obtain   func(string, domain.CertificateAuthority)
}

func (o *recoveryCertificateOwner) Held(context.Context, string, domain.CertificateAuthority) (time.Time, bool, error) {
	return o.expires, !o.expires.IsZero(), nil
}

func (o *recoveryCertificateOwner) Obtain(_ context.Context, host string, authority domain.CertificateAuthority) (time.Time, error) {
	o.requests++
	if o.obtain != nil {
		o.obtain(host, authority)
	}
	o.expires = o.issued
	return o.expires, nil
}

func TestRecoveryCertificateNeedsLocalHTTPSListener(t *testing.T) {
	now := time.Now()
	owner := &recoveryCertificateOwner{expires: now.Add(time.Hour)}
	nodes := NewAppNodes(AppNodeDeps{Certificates: owner})
	unbound := errors.New("listener unavailable")
	c := NewCertificateService(CertificateDeps{RecoveryMode: true, AppNodes: nodes, NoHTTPS: unbound, Now: func() time.Time { return now }})
	d := domain.Domain{Hostname: "app.example.com", Enabled: true, CertificateAuthority: domain.AuthorityLetsEncrypt}
	if _, err := c.UseRecoveryCertificate(t.Context(), domain.FirstNodeID, d, true); !errors.Is(err, unbound) || c.DashboardServed(d.Hostname) {
		t.Fatalf("adopt without HTTPS: %v", err)
	}
	owner.expires = time.Time{}
	if _, err := c.ReissueRecoveryCertificate(t.Context(), domain.FirstNodeID, d); !errors.Is(err, unbound) || owner.requests != 0 {
		t.Fatalf("reissue without HTTPS: %v; requests %d", err, owner.requests)
	}
}

func TestRecoveryCertificatesReadOwnerAndIssueOnlyExplicitly(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	d := domain.Domain{Hostname: "app.example.com", Enabled: true, CertificateAuthority: domain.AuthorityLetsEncrypt}
	local := &recoveryCertificateOwner{issued: now.Add(time.Hour)}
	remote := &recoveryCertificateOwner{expires: now.Add(-time.Hour), issued: now.Add(5 * time.Hour)}
	nodes := NewAppNodes(AppNodeDeps{Nodes: &NodeService{links: map[string]NodeLink{"remote": remote}}, Certificates: local})
	c := NewCertificateService(CertificateDeps{RecoveryMode: true, AppNodes: nodes, Now: func() time.Time { return now }})
	local.obtain = func(host string, authority domain.CertificateAuthority) {
		if host != d.Hostname || c.Requested(host) != authority {
			t.Fatal("the explicitly requested ACME challenge was not authorized on its owner")
		}
	}
	p, err := c.ReviewRecoveryCertificate(ctx, "remote", d)
	if err != nil || !p.Held || !p.Expired || !p.ExpiresAt.Equal(remote.expires) {
		t.Fatalf("remote review = %+v, %v", p, err)
	}
	p, err = c.ReviewRecoveryCertificate(ctx, domain.FirstNodeID, d)
	if err != nil || p.Held || p.ExpiresAt != nil {
		t.Fatalf("local review = %+v, %v", p, err)
	}
	if err := c.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	c.Track(ctx, domain.App{}, d)
	c.Reached(ctx, "remote")
	c.TrackDashboard(ctx, d.Hostname)
	c.CheckExpiry(ctx)
	if local.requests != 0 || remote.requests != 0 || c.Requested(d.Hostname) != domain.AuthorityNone || c.DashboardServed(d.Hostname) {
		t.Fatal("review or automatic callback authorized issuance or serving")
	}
	p, err = c.ReissueRecoveryCertificate(ctx, "remote", d)
	if err != nil || remote.requests != 1 || local.requests != 0 || !p.ExpiresAt.Equal(remote.issued) {
		t.Fatalf("remote reissue = %+v, %v; requests remote=%d local=%d", p, err, remote.requests, local.requests)
	}
	p, err = c.ReissueRecoveryCertificate(ctx, domain.FirstNodeID, d)
	if err != nil || local.requests != 1 || !p.ExpiresAt.Equal(local.issued) || !c.DashboardServed(d.Hostname) {
		t.Fatalf("local reissue = %+v, %v; requests %d", p, err, local.requests)
	}
	c.CheckExpiry(ctx)
	if c.Requested(d.Hostname) != domain.AuthorityNone || local.requests != 1 || remote.requests != 1 {
		t.Fatal("explicit reissue armed an automatic challenge or retry")
	}
}
