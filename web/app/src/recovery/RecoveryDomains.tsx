import { useState } from "react";
import { AuthorityNone, FirstNodeID, type RecoveryState } from "@/api/generated/domain";
import type { RecoveryChecklist, RecoveryDomain } from "@/api/generated/service";
import { useRecoveryDomain } from "@/api/recovery";
import { ReadError } from "@/components/read-error";
import { Button } from "@/components/ui/button";
import { NodeName, Row, Rows, appVerified } from "@/recovery/RecoveryInventory";
import { RecoveryActions } from "@/recovery/RecoveryActions";
import { formatUTCDateTime } from "@/lib/format";

export function RecoveryDomains({
  checklist,
  disabled,
}: {
  checklist: RecoveryChecklist;
  disabled: boolean;
}) {
  if (!checklist.domains.length)
    return <p className="m-0 p-4 text-muted-foreground">No enabled Domains to review.</p>;
  return (
    <Rows>
      {checklist.domains.map((domain) => {
        const app = checklist.inventory.apps.find((item) => item.app_id === domain.app_id);
        const appReady = domain.dashboard || (!!app && appVerified(app, checklist.state));
        const appHeld =
          !!app &&
          !appReady &&
          (checklist.state.resolutions[`app/${app.app_id}`] === "acknowledged" ||
            checklist.state.resolutions[`node/${app.node_id}`] === "acknowledged" ||
            (!!app.saved_node_id &&
              checklist.state.resolutions[`node/${app.saved_node_id}`] === "acknowledged"));
        return (
          <DomainRow
            key={domain.hostname}
            domain={domain}
            state={checklist.state}
            appReady={appReady}
            appHeld={appHeld}
            disabled={disabled}
          />
        );
      })}
    </Rows>
  );
}

function DomainRow({
  domain,
  state,
  appReady,
  appHeld,
  disabled,
}: {
  domain: RecoveryDomain;
  state: RecoveryState;
  appReady: boolean;
  appHeld: boolean;
  disabled: boolean;
}) {
  const id = domain.hostname;
  const [review, setReview] = useState(false);
  const query = useRecoveryDomain(id, review);
  const dns = query.data?.dns;
  const cert = query.data?.certificate;
  const acknowledged =
    appHeld ||
    state.resolutions[`domain/${id}`] === "acknowledged" ||
    state.resolutions[`node/${domain.node_id}`] === "acknowledged";
  const dnsReady =
    !!dns?.reconciled &&
    dns.token === state.resolutions[`dns/${id}`] &&
    dns.replacement_ip === state.public_ip;
  const wantsCert = domain.authority !== AuthorityNone;
  const certReady =
    !!cert?.held && !cert.expired && state.resolutions[`certificate/${id}`] === domain.node_id;
  const verified = !query.isError && dnsReady && (!wantsCert || certReady);
  const routesReady =
    domain.node_id === FirstNodeID || state.resolutions[`routes/${domain.node_id}`] === "reviewed";
  const gate = !state.public_ip
    ? "Confirm the replacement Public IP before applying changes."
    : !state.activated
      ? "Activate resolved resources before applying changes."
      : !appReady
        ? "Verify the serving App and its storage first."
        : !routesReady
          ? "Publish the serving App Node’s verified routes first."
          : undefined;
  const dnsChange = dns?.action === "create" || dns?.action === "update";
  const canApproveDNS = !!dns && !gate && !dnsReady && (dns.reconciled || dnsChange);
  const canUseCertificate = !gate && dnsReady && wantsCert && !!cert && !certReady;
  const reissue = !!cert && (!cert.held || cert.expired);
  const certificateAction = reissue ? "Reissue Certificate" : "Use existing Certificate";
  return (
    <Row
      title={<code className="font-mono">{id}</code>}
      status={verified ? "verified" : acknowledged ? "acknowledged" : "required"}
    >
      <p className="m-0 text-meta text-muted-foreground">
        {domain.dashboard ? (
          "Dashboard Domain"
        ) : (
          <>
            App <code className="font-mono">{domain.app_id}</code>
          </>
        )}{" "}
        · <NodeName id={domain.node_id} />
      </p>
      {!review && (
        <div>
          <Button variant="small" aria-label={`Review ${id}`} onClick={() => setReview(true)}>
            Review DNS and Certificate
          </Button>
        </div>
      )}
      {review && query.isPending && (
        <p className="m-0" role="status">
          Reading current DNS and Certificate…
        </p>
      )}
      {review && <ReadError query={query} what={`DNS and Certificate for ${id}`} inline />}
      {review && dns && cert && (
        <>
          <p className="m-0">
            Target Public IPv4: <code className="font-mono">{dns.public_ip || "Unknown"}</code>
            {dns.zone_name && (
              <>
                {" "}
                · Zone <code className="font-mono">{dns.zone_name}</code>
              </>
            )}
          </p>
          {!!dns.records.length && (
            <ul aria-label="Current DNS records" className="m-0 list-disc ps-5 text-meta">
              {dns.records.map((record) => (
                <li key={record.id}>
                  <code className="font-mono">
                    {record.type} {record.content}
                  </code>{" "}
                  · {record.managed ? "Managed" : "Not managed"} ·{" "}
                  {record.proxied ? "Proxied" : "DNS only"}
                </li>
              ))}
            </ul>
          )}
          {!!dns.addresses?.length && (
            <p className="m-0">
              Current DNS addresses: <code className="font-mono">{dns.addresses.join(", ")}</code>
            </p>
          )}
          {dns.conflict && (
            <p className="m-0 text-warn">
              {dns.action === "conflict" ? "DNS conflict: " : "DNS action required: "}
              {dns.conflict}. Fix it at the DNS provider and refresh inspection.
            </p>
          )}
          {dnsChange && (
            <p className="m-0">
              Proposed change:{" "}
              {dns.action === "create"
                ? "create an A record"
                : "update the reviewed managed A record"}{" "}
              to <code className="font-mono">{dns.public_ip}</code> (
              {dns.proxied ? "proxied" : "DNS only"}).
            </p>
          )}
          {dns.reconciled && (
            <p className="m-0">
              {dnsReady
                ? "DNS verified and approved."
                : "Current DNS matches the target; approve the review without changing records."}
            </p>
          )}
          <p className="m-0">
            <strong>Certificate:</strong>{" "}
            {!wantsCert
              ? "Not required (HTTP only)."
              : !cert.held
                ? "Missing on the owning Node."
                : cert.expired
                  ? "Expired."
                  : "Present on the owning Node."}
            {cert.expires_at && <> Expiry: {formatUTCDateTime(cert.expires_at)} UTC.</>}
          </p>
          {gate && !verified && <p className="m-0 text-muted-foreground">{gate}</p>}
        </>
      )}
      <RecoveryActions
        disabled={disabled}
        actions={[
          ...(!verified && !acknowledged
            ? [
                {
                  action: "acknowledge-domain",
                  id,
                  label: "Acknowledge and leave blocked",
                  accessibleName: `Acknowledge Domain ${id}`,
                },
              ]
            : []),
          ...(canApproveDNS && !query.isError && !query.isFetching
            ? [
                {
                  action: "apply-dns",
                  id,
                  token: dns.token,
                  label: dnsChange ? "Review DNS change" : "Approve matching DNS",
                  accessibleName: dnsChange
                    ? `Review DNS change for ${id}`
                    : `Approve matching DNS for ${id}`,
                  confirmation: dnsChange
                    ? {
                        title: "Apply reviewed DNS change?",
                        detail: `${dns.action === "create" ? "Create" : "Update"} the A record for ${id}${dns.action === "update" ? ` from ${dns.records.find((r) => r.id === dns.record_id)?.content ?? dns.records[0]?.content} to` : " pointing to"} ${dns.public_ip} (${dns.proxied ? "proxied" : "DNS only"}). Pantalan will refuse if the records have changed since this review.`,
                        label: "Apply DNS change",
                      }
                    : undefined,
                },
              ]
            : []),
          ...(canUseCertificate && !query.isError && !query.isFetching
            ? [
                {
                  action: reissue ? "reissue-certificate" : "use-certificate",
                  id,
                  label: certificateAction,
                  accessibleName: `${certificateAction} for ${id}`,
                  confirmation: reissue
                    ? {
                        title: "Request a replacement Certificate?",
                        detail: `Pantalan will request a new Certificate for ${id} on its owning Node. Issuance must succeed before the Domain can use it.`,
                        label: "Request Certificate",
                      }
                    : undefined,
                },
              ]
            : []),
        ]}
      />
    </Row>
  );
}
