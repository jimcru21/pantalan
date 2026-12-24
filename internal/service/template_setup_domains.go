package service

import (
	"context"
	"errors"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
)

type setupDomainDeclaration struct{ Name, Scheme, Hostname string }
type setupOriginSetting struct{ Name, Source, Domain string }

type templateDomainPlan struct {
	Input, Hostname string
	Options         domain.TemplateDomainOptions
	Step            int
}

func (s *TemplateSetupService) planDomains(ctx context.Context, d setupAppDeclaration, app domain.App, inputs map[string]string, options map[string]domain.TemplateDomainOptions, seen map[string]bool) ([]templateDomainPlan, map[string]string, error) {
	if len(d.domains) == 0 {
		return nil, nil, nil
	}
	planned := make([]templateDomainPlan, 0, len(d.domains))
	hostnames := make(map[string]string, len(d.domains))
	for _, decl := range d.domains {
		inputField := "inputs." + decl.Hostname
		hostname := strings.ToLower(strings.TrimSpace(inputs[decl.Hostname]))
		if err := domain.ValidateHostname(hostname); err != nil {
			return nil, nil, setupDomainField(inputField, err)
		}
		if seen[hostname] {
			return nil, nil, domain.InvalidField(inputField, "Use a different hostname for each Domain.")
		}
		seen[hostname] = true
		if err := s.store.CheckTemplateHostname(ctx, hostname); err != nil {
			return nil, nil, setupDomainField(inputField, err)
		}
		option := options[decl.Hostname]
		if decl.Scheme == "http" && option.CertificateAuthority == "" {
			option.CertificateAuthority = domain.AuthorityNone
		}
		if (decl.Scheme == "http") != (option.CertificateAuthority == domain.AuthorityNone) {
			return nil, nil, domain.InvalidField("certificate_authority."+decl.Hostname, "The Certificate authority must match the Template Domain’s HTTP or HTTPS scheme.")
		}
		dom, err := s.apps.prepareDomain(ctx, hostname, "", option.CertificateAuthority, option.ReplaceDNSRecord)
		if err != nil {
			return nil, nil, setupDomainField("certificate_authority."+decl.Hostname, err)
		}
		if option.ReplaceDNSRecord == nil {
			if err := s.apps.checkDomainDNS(ctx, app, dom.Hostname); err != nil {
				return nil, nil, setupDomainField("replace_dns_record."+decl.Hostname, err)
			}
		}
		option.CertificateAuthority = dom.CertificateAuthority
		hostnames[decl.Name] = hostname
		planned = append(planned, templateDomainPlan{Input: decl.Hostname, Hostname: hostname, Options: option})
	}
	var env map[string]string
	if len(d.origins) > 0 {
		env = make(map[string]string, len(d.origins))
		for _, setting := range d.origins {
			env[setting.Name] = "https://" + hostnames[setting.Domain]
		}
	}
	return planned, env, domain.ValidateEnv(env)
}

func setupDomainField(name string, err error) error {
	var field *domain.FieldError
	if errors.As(err, &field) {
		return &domain.FieldError{Field: name, Kind: field.Kind, Msg: field.Msg}
	}
	return err
}

func (s *TemplateSetupService) applyDomain(ctx context.Context, app domain.App, r TemplateSetupRecord, p templateDomainPlan) error {
	if d, ok := domain.FindDomain(app.Domains, p.Hostname); ok {
		// If we stopped after the insert, recovery keeps records but doesn't replace conflicts.
		if p.Options.ReplaceDNSRecord != nil && *p.Options.ReplaceDNSRecord && !d.ManualDNSRecord {
			s.apps.dns.Replace(ctx, d.Hostname)
		}
		return nil
	}
	d, err := s.apps.prepareDomain(ctx, p.Hostname, "", p.Options.CertificateAuthority, p.Options.ReplaceDNSRecord)
	if err != nil {
		return err
	}
	return s.apps.addDomain(ctx, app.ID, d, p.Options.ReplaceDNSRecord, func(ctx context.Context, appID string, d domain.Domain) error {
		return s.store.CreateTemplateDomain(ctx, r.ProjectID, r.ID, appID, d)
	})
}
