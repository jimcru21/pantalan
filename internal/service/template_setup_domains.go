package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
)

type setupDomainDeclaration struct{ Name, Scheme, Hostname string }

type templateDomainPlan struct {
	Input, Hostname string
	Options         domain.TemplateDomainOptions
	Step            int
}

func (s *TemplateSetupService) planDomains(ctx context.Context, d setupAppDeclaration, app domain.App, inputs map[string]string, options map[string]domain.TemplateDomainOptions, seen map[string]bool) ([]templateDomainPlan, error) {
	if len(d.domains) == 0 {
		return nil, nil
	}
	planned := make([]templateDomainPlan, 0, len(d.domains))
	for _, decl := range d.domains {
		inputField := domain.TemplateFieldInputs + decl.Hostname
		hostname := strings.ToLower(strings.TrimSpace(inputs[decl.Hostname]))
		if err := domain.ValidateHostname(hostname); err != nil {
			return nil, setupDomainField(inputField, err)
		}
		if seen[hostname] {
			return nil, domain.InvalidField(inputField, "Use a different hostname for each Domain.")
		}
		seen[hostname] = true
		if err := s.store.CheckTemplateHostname(ctx, hostname); err != nil {
			return nil, setupDomainField(inputField, err)
		}
		option := options[decl.Hostname]
		if decl.Scheme == domain.TemplateSchemeHTTP && option.CertificateAuthority == "" {
			option.CertificateAuthority = domain.AuthorityNone
		}
		authorityField := domain.TemplateFieldAuthority + decl.Hostname
		if (decl.Scheme == domain.TemplateSchemeHTTPS) == (option.CertificateAuthority == domain.AuthorityNone) {
			return nil, domain.InvalidField(authorityField, "The Certificate authority must match the Template Domain’s HTTP or HTTPS scheme.")
		}
		dom, err := s.apps.prepareDomain(ctx, hostname, "", option.CertificateAuthority, option.ReplaceDNSRecord)
		if err != nil {
			return nil, setupDomainField(authorityField, err)
		}
		token := option.DNSConflictToken
		option.DNSConflictToken = ""
		if !dom.ManualDNSRecord {
			dns := s.apps.dns
			p, _, err := dns.plan(ctx, s.apps.serving.Node(ctx, app), hostname)
			if err != nil {
				if option.ReplaceDNSRecord != nil {
					return nil, err
				}
				s.log.Warn("read a Template Domain's DNS records", "hostname", hostname, "err", err)
			}
			if len(p.conflicts) > 0 {
				option.DNSConflictToken = p.conflictToken(hostname)
				if option.ReplaceDNSRecord == nil || token != option.DNSConflictToken {
					return nil, &TemplateDNSConflict{
						FieldError: &domain.FieldError{
							Field: domain.TemplateFieldReplaceDNS + decl.Hostname, Kind: domain.ErrConflict,
							Msg: fmt.Sprintf("%s already has %s.", hostname, describeConflict(p.conflicts)),
						},
						Token: option.DNSConflictToken,
					}
				}
			}
		}
		option.CertificateAuthority = dom.CertificateAuthority
		planned = append(planned, templateDomainPlan{Input: decl.Hostname, Hostname: hostname, Options: option})
	}
	return planned, nil
}

// TemplateDNSConflict describes the live set the operator may consent to replace.
type TemplateDNSConflict struct {
	*domain.FieldError
	Token string
}

func (e *TemplateDNSConflict) Unwrap() error { return e.FieldError }

func setupDomainField(name string, err error) error {
	var field *domain.FieldError
	if errors.As(err, &field) {
		return &domain.FieldError{Field: name, Kind: field.Kind, Msg: field.Msg}
	}
	return err
}

func (s *TemplateSetupService) applyDomain(ctx context.Context, app domain.App, r TemplateSetupRecord, p templateDomainPlan) error {
	token := p.Options.DNSConflictToken
	var approval *string
	if token != "" {
		approval = &token
	}
	var record *domain.DNSRecord
	finish, err := s.apps.serving.changeDomains(ctx, app.ID, p.Hostname, func(ctx context.Context, hostname string) {
		record = s.apps.dns.keepRecord(ctx, hostname, approval)
	}, func(before domain.App) error {
		if d, ok := domain.FindDomain(before.Domains, p.Hostname); ok {
			if d.CertificateAuthority != p.Options.CertificateAuthority || !d.Serves() {
				approval = nil
			}
			return nil
		}
		d, err := s.apps.prepareDomain(ctx, p.Hostname, "", p.Options.CertificateAuthority, p.Options.ReplaceDNSRecord)
		if err != nil {
			return err
		}
		return s.store.CreateTemplateDomain(ctx, r.ProjectID, r.ID, app.ID, d)
	})
	if err != nil {
		return err
	}
	finish(ctx)
	if record != nil && record.Status == domain.DNSRecordConflict && p.Options.ReplaceDNSRecord != nil && *p.Options.ReplaceDNSRecord {
		return domain.ConflictingField(domain.TemplateFieldReplaceDNS+p.Input,
			fmt.Sprintf("DNS records for %s changed. Resolve the conflict in the App’s Domains before resuming.", p.Hostname))
	}
	return nil
}
