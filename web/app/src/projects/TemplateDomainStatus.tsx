import { Link } from "react-router";
import { isNotFound, useApp } from "@/api/apps";
import {
  AppStateRunning,
  AuthorityCloudflareOriginCA,
  AuthorityLetsEncryptStaging,
  AuthorityNone,
  CertificateIssued,
  DNSRecordManaged,
  SSLModeStrict,
  type Domain,
  type TemplateSetup,
  type TemplateSetupApp,
  TemplateSetupAbandoned,
  TemplateSetupComplete,
} from "@/api/generated/domain";
import { CertificateBadge, DNSRecordBadge } from "@/components/domain-badges";

export function TemplateDomainStatus({
  app,
  status,
}: {
  app: TemplateSetupApp;
  status: TemplateSetup["status"];
}) {
  const hosts = app.domain_hostnames;
  if (!hosts?.length) return null;
  return (
    <div>
      <dt>Public Domains</dt>
      <dd className="max-sm:col-span-full">
        {app.id ? (
          <DomainRows appId={app.id} hosts={hosts} status={status} />
        ) : (
          <ul className="m-0 grid list-none gap-2 p-0">
            {hosts.map((host) => (
              <li key={host}>
                <code className="font-mono text-code">{host}</code> ·{" "}
                {status === TemplateSetupAbandoned ? "Not created" : "Not yet created"}
              </li>
            ))}
          </ul>
        )}
      </dd>
    </div>
  );
}

function DomainRows({
  appId,
  hosts,
  status,
}: {
  appId: string;
  hosts: string[];
  status: TemplateSetup["status"];
}) {
  const app = useApp(appId);
  if (app.isError)
    return isNotFound(app.error) ? "App removed" : "Couldn’t read this App’s Domains.";
  const resource = app.data;
  if (!resource) return "Reading Domains…";
  const path = `/apps/${encodeURIComponent(appId)}/domains#dns-target`;
  return (
    <ul className="m-0 grid list-none gap-3 p-0">
      {hosts.map((host) => {
        const domain = resource.domains.find((candidate) => candidate.hostname === host);
        return (
          <li key={host} className="grid gap-1">
            <code className="font-mono text-code">{host}</code>
            {domain ? (
              <>
                {domain.enabled ? (
                  <div className="flex flex-wrap gap-x-3 gap-y-1">
                    <DNSRecordBadge status={domain.dns_record.status} />
                    {domain.certificate_authority === AuthorityNone ? (
                      <span className="text-meta text-muted-foreground">HTTP only</span>
                    ) : (
                      <CertificateBadge
                        certificate={domain.certificate}
                        staging={domain.certificate_authority === AuthorityLetsEncryptStaging}
                      />
                    )}
                  </div>
                ) : (
                  <span className="text-meta text-muted-foreground">Off</span>
                )}
                <div className="flex flex-wrap gap-x-3 gap-y-1 text-meta">
                  <Link to={path}>Manage Domain</Link>
                  {resource.state === AppStateRunning && readyToOpen(domain) && (
                    <a
                      href={`${domain.certificate_authority === AuthorityNone ? "http" : "https"}://${host}`}
                      target="_blank"
                      rel="noreferrer"
                      aria-label={`Open ${host}`}
                    >
                      Open {domain.certificate_authority === AuthorityNone ? "HTTP" : "HTTPS"}
                    </a>
                  )}
                </div>
              </>
            ) : (
              <span className="text-meta text-muted-foreground">
                {status === TemplateSetupComplete
                  ? "Removed"
                  : status === TemplateSetupAbandoned
                    ? "Not created"
                    : "Not yet created"}
              </span>
            )}
          </li>
        );
      })}
    </ul>
  );
}

function readyToOpen(d: Domain) {
  if (!d.enabled || d.dns_record.status !== DNSRecordManaged) return false;
  if (d.certificate_authority === AuthorityNone) return true;
  if (d.certificate_authority === AuthorityLetsEncryptStaging) return false;
  if (
    d.certificate_authority === AuthorityCloudflareOriginCA &&
    d.cloudflare_ssl_mode !== SSLModeStrict
  )
    return false;
  return d.certificate.status === CertificateIssued;
}
