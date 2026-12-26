import { useState } from "react";
import { AuthorityNone, FirstNodeID, type RecoveryState } from "@/api/generated/domain";
import {
  RecoveryAcknowledged,
  RecoveryAcknowledgeDomain,
  RecoveryApplyDNS,
  RecoveryDNSConflict,
  RecoveryDNSCreate,
  RecoveryDNSUpdate,
  RecoveryReissueCertificate,
  RecoveryRoutesReviewed,
  RecoveryUseCertificate,
  type RecoveryChecklist,
  type RecoveryDomain,
} from "@/api/generated/service";
import { useRecoveryDomain } from "@/api/recovery";
import { ReadError } from "@/components/read-error";
import { Button } from "@/components/ui/button";
import { NodeName, Row, Rows, appAcknowledged, appVerified } from "@/recovery/RecoveryInventory";
import { RecoveryActions } from "@/recovery/RecoveryActions";
import {
  certificateResolution,
  dnsResolution,
  domainResolution,
  nodeResolution,
  routesResolution,
} from "@/recovery/resolutions";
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
        const appHeld = !!app && !appReady && appAcknowledged(app, checklist.state);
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
  const approvedDNS = dnsResolution(state, id);
  const approvedCertificate = certificateResolution(state, id);
  const previouslyApproved = !!(approvedDNS || approvedCertificate);
  const query = useRecoveryDomain(id, review || previouslyApproved);
  const checking = (review || previouslyApproved) && query.isPending;
  const dns = query.data?.dns;
  const cert = query.data?.certificate;
  const acknowledged =
    appHeld ||
    domainResolution(state, id) === RecoveryAcknowledged ||
    nodeResolution(state, domain.node_id) === RecoveryAcknowledged;
  const dnsReady =
    !!dns?.reconciled && dns.token === approvedDNS && dns.replacement_ip === state.public_ip;
  const wantsCert = domain.authority !== AuthorityNone;
  const certReady = !!cert?.held && !cert.expired && approvedCertificate === domain.node_id;
  const routesReady =
    domain.node_id === FirstNodeID ||
    routesResolution(state, domain.node_id) === RecoveryRoutesReviewed;
  const verified =
    appReady && routesReady && query.isSuccess && dnsReady && (!wantsCert || certReady);
  const gate = !state.public_ip
    ? "Confirm the replacement Public IP before applying changes."
    : !state.activated
      ? "Activate resolved resources before applying changes."
      : !appReady
        ? "Verify the serving App and its storage first."
        : !routesReady
          ? "Publish the serving App Node’s verified routes first."
          : undefined;
  const dnsChange = dns?.action === RecoveryDNSCreate || dns?.action === RecoveryDNSUpdate;
  const currentReview =
    review && query.isSuccess && !query.isFetching && dns?.replacement_ip === state.public_ip;
  const canApproveDNS =
    currentReview && !!dns && !gate && !dnsReady && (dns.reconciled || dnsChange);
  const canUseCertificate = currentReview && !gate && dnsReady && wantsCert && !!cert && !certReady;
  const oldRecord = dns?.records.find((r) => r.id === dns.record_id);
  const reissue = !!cert && (!cert.held || cert.expired);
  const certificateAction = reissue ? "Reissue Certificate" : "Use existing Certificate";
  return (
    <Row
      title={<code className="font-mono">{id}</code>}
      status={
        checking ? "checking" : verified ? "verified" : acknowledged ? "acknowledged" : "required"
      }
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
      <div>
        <Button
          variant="small"
          aria-label={review ? `Hide review for ${id}` : `Review ${id}`}
          aria-expanded={review}
          onClick={async () => {
            if (!review) await query.refetch();
            setReview(!review);
          }}
        >
          {review ? "Hide review" : "Review DNS and Certificate"}
        </Button>
      </div>
      {(review || previouslyApproved) && (
        <ReadError query={query} what={`DNS and Certificate for ${id}`} inline />
      )}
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
              {dns.action === RecoveryDNSConflict ? "DNS conflict: " : "DNS action required: "}
              {dns.conflict}. Fix it at the DNS provider and refresh inspection.
            </p>
          )}
          {dnsChange && (
            <p className="m-0">
              Proposed change:{" "}
              {dns.action === RecoveryDNSCreate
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
          ...(!checking && !verified && !acknowledged
            ? [
                {
                  action: RecoveryAcknowledgeDomain,
                  id,
                  label: "Acknowledge and leave blocked",
                  accessibleName: `Acknowledge Domain ${id}`,
                },
              ]
            : []),
          ...(canApproveDNS
            ? [
                {
                  action: RecoveryApplyDNS,
                  id,
                  token: dns.token,
                  label: dnsChange ? "Review DNS change" : "Approve matching DNS",
                  accessibleName: dnsChange
                    ? `Review DNS change for ${id}`
                    : `Approve matching DNS for ${id}`,
                  confirmation: dnsChange
                    ? {
                        title: "Apply reviewed DNS change?",
                        detail: (
                          <>
                            {dns.action === RecoveryDNSCreate ? "Create" : "Update"} the A record
                            for <code className="font-mono">{id}</code>
                            {oldRecord ? (
                              <>
                                {" "}
                                from <code className="font-mono">{oldRecord.content}</code> to
                              </>
                            ) : (
                              " pointing to"
                            )}{" "}
                            <code className="font-mono">{dns.public_ip}</code> (
                            {dns.proxied ? "proxied" : "DNS only"}). Pantalan will refuse if the
                            records have changed since this review.
                          </>
                        ),
                        label: "Apply DNS change",
                      }
                    : undefined,
                },
              ]
            : []),
          ...(canUseCertificate
            ? [
                {
                  action: reissue ? RecoveryReissueCertificate : RecoveryUseCertificate,
                  id,
                  label: certificateAction,
                  accessibleName: `${certificateAction} for ${id}`,
                  confirmation: reissue
                    ? {
                        title: "Request a replacement Certificate?",
                        detail: (
                          <>
                            Pantalan will request a new Certificate for{" "}
                            <code className="font-mono">{id}</code> on its owning Node. Issuance
                            must succeed before the Domain can use it.
                          </>
                        ),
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
