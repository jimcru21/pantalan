package service

import (
	"context"
	"fmt"

	"github.com/pantalan/pantalan/internal/domain"
)

type RecoveryDomainReview struct {
	DNS         RecoveryDNSPlan     `json:"dns"`
	Certificate RecoveryCertificate `json:"certificate"`
}

func (r *RecoveryMode) ReviewDomain(ctx context.Context, hostname string) (RecoveryDomainReview, error) {
	s, err := r.store.RecoveryState(ctx)
	if err != nil {
		return RecoveryDomainReview{}, err
	}
	ref, d, err := r.recoveryDomain(ctx, hostname)
	if err != nil {
		return RecoveryDomainReview{}, err
	}
	cert, err := r.serving.certs.ReviewRecoveryCertificate(ctx, ref.NodeID, d)
	if err != nil {
		return RecoveryDomainReview{}, err
	}
	dns, err := r.serving.dns.ReviewRecoveryDomain(ctx, ref.NodeID, d, s.PublicIP)
	return RecoveryDomainReview{DNS: dns, Certificate: cert}, err
}

func (r *RecoveryMode) recoveryDomain(ctx context.Context, hostname string) (RecoveryDomain, domain.Domain, error) {
	all, err := r.domains(ctx)
	if err != nil {
		return RecoveryDomain{}, domain.Domain{}, err
	}
	for _, ref := range all {
		if ref.Hostname == hostname {
			if ref.Dashboard {
				return ref, domain.Domain{Hostname: ref.Hostname, Enabled: true, CertificateAuthority: ref.Authority, ManualDNSRecord: true}, nil
			}
			app, err := r.store.GetApp(ctx, ref.AppID)
			if err != nil {
				return ref, domain.Domain{}, err
			}
			if d, ok := domain.FindDomain(app.Domains, hostname); ok {
				return ref, d, nil
			}
		}
	}
	return RecoveryDomain{}, domain.Domain{}, domain.ErrNotFound
}

func (r *RecoveryMode) resolveDomain(ctx context.Context, s *domain.RecoveryState, action RecoveryDecision) error {
	if !s.Activated || s.PublicIP == "" {
		return recoveryBlocked("activate and confirm the replacement Public IP before taking up DNS or Certificates")
	}
	ref, d, err := r.recoveryDomain(ctx, action.ID)
	if err != nil {
		return err
	}
	if ref.AppID != "" {
		i, err := r.inspect(ctx)
		if err != nil {
			return err
		}
		a := inspectedApp(i, ref.AppID)
		if !reviewedApp(*s, a) || r.protectedNode(*s, i, ref.NodeID) {
			return recoveryBlocked("verify the Domain's App and its serving Node first")
		}
		if !domain.IsFirstNode(ref.NodeID) && s.Resolution(domain.RecoveryRoutesPrefix, ref.NodeID) != RecoveryRoutesReviewed {
			return recoveryBlocked("review and publish the serving App Node's routes first")
		}
	}
	if action.Action == RecoveryApplyDNS {
		plan, err := r.serving.dns.ApplyRecoveryDomain(ctx, ref.NodeID, d, s.PublicIP, action.Token)
		if err != nil {
			return err
		}
		s.SetResolution(domain.RecoveryDNSPrefix, d.Hostname, plan.Token)
		return nil
	}
	if err := r.serving.dns.CheckRecoveryDNS(ctx, ref.NodeID, d, s.PublicIP, s.Resolution(domain.RecoveryDNSPrefix, d.Hostname)); err != nil {
		return err
	}
	if action.Action == RecoveryReissueCertificate {
		if _, err := r.serving.certs.ReissueRecoveryCertificate(ctx, ref.NodeID, d); err != nil {
			return err
		}
	}
	if _, err := r.serving.certs.UseRecoveryCertificate(ctx, ref.NodeID, d, ref.Dashboard); err != nil {
		return err
	}
	s.SetResolution(domain.RecoveryCertificatePrefix, d.Hostname, ref.NodeID)
	if ref.Dashboard {
		r.nodes.local.router.ServeDashboard(ref.Hostname)
		return nil
	}
	if !domain.IsFirstNode(ref.NodeID) {
		return r.publishAdded(ctx, *s, ref.NodeID)
	}
	return r.refreshLocal(ctx, *s)
}

func (r *RecoveryMode) loadRecoveryCertificates(ctx context.Context, s domain.RecoveryState, node string) error {
	domains, err := r.domains(ctx)
	if err != nil {
		return err
	}
	for _, d := range domains {
		if d.NodeID != node || s.Resolution(domain.RecoveryCertificatePrefix, d.Hostname) != node {
			continue
		}
		_, definition, err := r.recoveryDomain(ctx, d.Hostname)
		if err != nil {
			return err
		}
		if d.AppID != "" && domain.IsFirstNode(node) {
			if _, ok := r.serving.route(d.AppID); !ok {
				continue
			}
		}
		if _, err := r.serving.certs.UseRecoveryCertificate(ctx, node, definition, d.Dashboard); err != nil {
			r.serving.deps.Log.Warn("load a reviewed Recovery Mode Certificate", "hostname", d.Hostname, "err", err)
			continue
		}
		if d.Dashboard {
			r.nodes.local.router.ServeDashboard(d.Hostname)
		}
	}
	return nil
}

func (r *RecoveryMode) checkCompleteDomain(ctx context.Context, s domain.RecoveryState, ref RecoveryDomain) error {
	_, d, err := r.recoveryDomain(ctx, ref.Hostname)
	if err != nil {
		return err
	}
	if err := r.serving.dns.CheckRecoveryDNS(ctx, ref.NodeID, d, s.PublicIP, s.Resolution(domain.RecoveryDNSPrefix, d.Hostname)); err != nil {
		return recoveryBlocked(fmt.Sprintf("DNS for %s is not reconciled", d.Hostname))
	}
	if d.GetsCertificate() {
		cert, err := r.serving.certs.ReviewRecoveryCertificate(ctx, ref.NodeID, d)
		if err != nil || !cert.Held || cert.Expired || s.Resolution(domain.RecoveryCertificatePrefix, d.Hostname) != ref.NodeID {
			return recoveryBlocked(fmt.Sprintf("Certificate for %s is not reconciled", d.Hostname))
		}
	}
	return nil
}
