import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Link } from "react-router";
import {
  type AppListItem,
  type Node,
  StatusDown,
  StatusUnreachable,
} from "@/api/generated/httpapi";
import { isEarlier } from "@/api/apps";
import {
  AppStateRunning,
  AppStateStopped,
  AuthorityCloudflareOriginCA,
  CertificateFailed,
  CertificateIssued,
  CertificatePending,
  type CertificateStatus,
  type Domain,
  DeploymentFailed,
} from "@/api/generated/domain";
import { useRetryCertificate } from "@/api/domains";
import { useProjectName } from "@/api/projects";
import { DeploymentLink } from "@/apps/DeploymentLog";
import { DeploymentStatus } from "@/apps/DeploymentStatus";
import { RedeployButton } from "@/apps/RedeployButton";
import { clock } from "@/components/read-error";
import { pillClass } from "@/components/status-pill";
import { nodeLevels } from "@/components/node-level";
import { formatAge, revisionLabel } from "@/lib/format";
import { buttonClass } from "@/components/form";
import { Spinner } from "@/components/spinner";
import { cn } from "@/lib/utils";
import { certificateProblem, explainDeployError } from "@/lib/explain";
import { EditAppButton } from "@/apps/EditAppButton";
import { overviewNodeIssues } from "./node-issues";

/**
 * Current infrastructure blockers lead. Cached issues stay available for
 * diagnosis, but cannot offer a recovery action based on an old reading.
 */
export function Attention({
  node,
  nodeSince,
  apps,
  appsSince,
  appsUpdatedAt,
}: {
  node?: Node;
  nodeSince?: number;
  apps?: AppListItem[];
  appsSince?: number;
  appsUpdatedAt: number;
}) {
  const [receipts, setReceipts] = useState<RetryReceipt[]>([]);
  const failed = useMemo(
    () =>
      (apps ?? []).filter(
        (a) => a.latest_deployment?.status === DeploymentFailed && a.state !== AppStateStopped,
      ),
    [apps],
  );
  const certificates = useMemo(
    () =>
      (apps ?? []).flatMap((app) =>
        app.domains.flatMap((domain) => {
          if (!domain.enabled || domain.certificate.status !== CertificateFailed) return [];
          const receipt = receipts.find(
            (item) => item.key === certificateKey(app.id, domain.hostname),
          );
          return receipt && receipt.at >= appsUpdatedAt ? [] : [{ app, domain }];
        }),
      ),
    [apps, appsUpdatedAt, receipts],
  );
  const nodeIssues = useMemo(() => overviewNodeIssues(node), [node]);
  const projectName = useProjectName({ enabled: failed.length > 0 });
  const updates = useRef<HTMLParagraphElement>(null);
  const previous = useRef<{ apps?: Map<string, string>; node?: Map<string, string> }>({});

  useEffect(() => {
    const added: string[] = [];
    const cleared: string[] = [];
    const changes = (source: "apps" | "node", issues: Iterable<readonly [string, string]>) => {
      const current = new Map(issues);
      const before = previous.current[source];
      previous.current[source] = current;
      if (!before) return;
      for (const [key, title] of current) if (!before.has(key)) added.push(title);
      for (const [key, title] of before) if (!current.has(key)) cleared.push(title);
    };

    // An unreadable source has not cleared its incidents.
    if (apps && !appsSince) {
      changes("apps", [
        ...failed.map(
          (app) => [`${app.id}:${app.latest_deployment?.id}`, `${app.name} Deployment`] as const,
        ),
        ...certificates.map(
          ({ app, domain }) =>
            [certificateKey(app.id, domain.hostname), `${domain.hostname} Certificate`] as const,
        ),
      ]);
    }
    if (node && !nodeSince) {
      changes(
        "node",
        nodeIssues.map(({ message, level }) => [`${level}:${message}`, message]),
      );
    }
    if ((added.length || cleared.length) && updates.current) {
      updates.current.textContent = [
        added.length === 1
          ? `New issue: ${added[0]}.`
          : added.length
            ? `${added.length} new issues need attention.`
            : "",
        cleared.length === 1
          ? `No longer listed: ${cleared[0]}.`
          : cleared.length
            ? `${cleared.length} issues are no longer listed.`
            : "",
      ]
        .filter(Boolean)
        .join(" ");
    }
  }, [apps, appsSince, failed, certificates, node, nodeSince, nodeIssues]);

  const appRows: ReactNode[] = failed.map((app) => (
    <FailedApp key={app.id} app={app} project={projectName(app.project_id)} since={appsSince} />
  ));
  for (const { app, domain } of certificates) {
    appRows.push(
      <FailedCertificate
        key={certificateKey(app.id, domain.hostname)}
        app={app}
        domain={domain}
        since={appsSince}
        onRetried={(receipt) =>
          setReceipts((previous) => [
            ...previous.filter((item) => item.key !== receipt.key),
            receipt,
          ])
        }
      />,
    );
  }
  const nodeRows = nodeIssues.map(({ message, level, to, action }) => (
    <Row
      key={`node:${message}`}
      since={nodeSince}
      source="Node"
      pill={
        <span className={cn(pillClass, nodeLevels[level]?.badge)}>{nodeLevels[level]?.label}</span>
      }
    >
      <p className="m-0 min-w-0 flex-1 max-sm:w-full">{message}</p>
      {to && <Link to={to}>{action}</Link>}
    </Row>
  ));
  const total = nodeRows.length + appRows.length;
  const blocker = nodeIssues.some(
    ({ level }) => level === StatusDown || level === StatusUnreachable,
  );
  const nodeFirst = Boolean(nodeSince) === Boolean(appsSince) ? blocker : !nodeSince;
  const cached = (nodeSince ? nodeRows.length : 0) + (appsSince ? appRows.length : 0);
  const current = total - cached;
  return (
    <>
      <p ref={updates} role="status" aria-label="Attention updates" className="sr-only" />
      {total > 0 && (
        <section
          aria-label="Needs attention"
          className={cn(
            "min-w-0 overflow-hidden rounded-md border bg-card shadow-card",
            current > 0 && "border-warn",
          )}
        >
          <h2
            className={cn(
              "m-0 px-4 py-3 text-sm font-semibold",
              current > 0 ? "bg-warn-soft text-warn" : "bg-secondary",
            )}
          >
            {current === 1
              ? "1 thing needs attention"
              : current > 1
                ? `${current} things need attention`
                : "Last known issues"}
            {current > 0 && cached > 0 && ` · ${cached} from the last reading`}
          </h2>
          {appsSince && appRows.length > 0 && (
            <p className="m-0 border-t px-4 py-2 text-meta text-muted-foreground">
              Recovery actions return when the Apps can be read again.
            </p>
          )}
          <ul className="m-0 list-none p-0">
            {nodeFirst ? [...nodeRows, ...appRows] : [...appRows, ...nodeRows]}
          </ul>
        </section>
      )}
      <div role="status" className="sr-only">
        {receipts.map((receipt) => (
          <span key={receipt.key}>{retryMessage(receipt, apps, appsUpdatedAt, appsSince)}</span>
        ))}
      </div>
      {receipts.length > 0 && (
        <section aria-label="Certificate retries" className="rounded-md border bg-card">
          <h2 className="m-0 px-4 py-3 text-sm font-semibold">Certificate retries</h2>
          {receipts.map((receipt) => (
            <RetryResult
              key={receipt.key}
              receipt={receipt}
              message={retryMessage(receipt, apps, appsUpdatedAt, appsSince)}
            />
          ))}
        </section>
      )}
    </>
  );
}

function Row({
  pill,
  since,
  source = "Apps",
  children,
}: {
  pill: ReactNode;
  since?: number;
  source?: string;
  children: ReactNode;
}) {
  return (
    // Stacked on a phone, so the words get the full width.
    <li className="grid justify-items-start gap-2 border-t border-hairline px-4 py-3 sm:flex sm:flex-wrap sm:items-center sm:gap-x-3">
      {since ? (
        <span className="inline-flex flex-wrap items-center gap-x-2 gap-y-1">
          <span className="grayscale">{pill}</span>
          <span className="text-meta text-muted-foreground">
            {source} last read at {clock(since)}
          </span>
        </span>
      ) : (
        pill
      )}
      {children}
    </li>
  );
}

function FailedApp({ app, project, since }: { app: AppListItem; project: string; since?: number }) {
  const d = app.latest_deployment!;
  const explained = explainDeployError(d.error);
  return (
    <Row pill={<DeploymentStatus status={DeploymentFailed} />} since={since}>
      <p className="m-0 min-w-0 flex-1 max-sm:w-full">
        <Link to={`/apps/${encodeURIComponent(app.id)}`} className="font-semibold hover:underline">
          {app.name}
        </Link>{" "}
        in {project} failed to deploy {formatAge(d.finished_at ?? d.created_at)}
        {explained ? (
          <>. {explained.says}</>
        ) : d.error ? (
          <>
            :{" "}
            <span className={since ? "text-muted-foreground" : "text-destructive"}>{d.error}</span>.
          </>
        ) : (
          "."
        )}
        {app.state === AppStateRunning &&
          (since
            ? " The previous Deployment was still live at the last reading."
            : " The previous Deployment is still live.")}
        {explained && (
          <span className="block font-mono text-code [overflow-wrap:anywhere] text-muted-foreground">
            {d.error}
          </span>
        )}
      </p>
      {!since && explained?.edit && (
        <EditAppButton app={app} fix={{ label: explained.edit, failure: explained.says }} />
      )}
      <DeploymentLink deployment={d} label="View Deployment Log" />
      {!since && isEarlier(d) && (
        <RedeployButton
          appId={app.id}
          deploymentId={d.id}
          revision={revisionLabel(d)}
          label="Retry failed Deployment"
        />
      )}
    </Row>
  );
}

const certificateKey = (appId: string, hostname: string) => `certificate:${appId}:${hostname}`;

type RetryReceipt = {
  key: string;
  appId: string;
  hostname: string;
  initialStatus?: CertificateStatus;
  at: number;
  restoreFocus: boolean;
};

function retryMessage(
  receipt: RetryReceipt,
  apps: AppListItem[] | undefined,
  appsUpdatedAt: number,
  appsSince: number | undefined,
) {
  const refreshed = appsUpdatedAt > receipt.at;
  const status = refreshed
    ? apps
        ?.find(({ id }) => id === receipt.appId)
        ?.domains.find(({ hostname }) => hostname === receipt.hostname)?.certificate.status
    : receipt.initialStatus;
  const outcome =
    status === CertificateFailed
      ? "Certificate failed again."
      : status === CertificateIssued
        ? "Certificate issued."
        : status === CertificatePending
          ? "Waiting for a Certificate."
          : "Certificate status is unavailable.";
  return `${receipt.hostname}: Retry requested. ${outcome}${refreshed && appsSince ? ` Apps last read at ${clock(appsSince)}.` : ""}`;
}

function RetryResult({ receipt, message }: { receipt: RetryReceipt; message: string }) {
  const result = useRef<HTMLParagraphElement>(null);
  useEffect(() => {
    if (receipt.restoreFocus) result.current?.focus();
  }, [receipt]);
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 border-t px-4 py-3 text-meta">
      <p ref={result} tabIndex={-1} className="m-0">
        {message}
      </p>
      <Link to={`/apps/${encodeURIComponent(receipt.appId)}/domains`}>View Domains</Link>
    </div>
  );
}

function FailedCertificate({
  app,
  domain: d,
  since,
  onRetried,
}: {
  app: AppListItem;
  domain: Domain;
  since?: number;
  onRetried: (receipt: RetryReceipt) => void;
}) {
  const retry = useRetryCertificate(app.id);
  const problem = certificateProblem(d.certificate.error);
  const domainsPath = `/apps/${encodeURIComponent(app.id)}/domains`;
  const startRetry = async (button: HTMLButtonElement) => {
    if (retry.isPending) return;
    const hadFocus = document.activeElement === button;
    // The successful mutation may remove this failed row before the caller can focus its receipt.
    const result = await retry.mutateAsync(d.hostname).catch(() => undefined);
    if (!result) return; // The mutation's error is shown below.
    onRetried({
      key: certificateKey(app.id, d.hostname),
      appId: app.id,
      hostname: d.hostname,
      initialStatus: result.domains.find(({ hostname }) => hostname === d.hostname)?.certificate
        .status,
      at: Date.now(),
      restoreFocus:
        hadFocus && (document.activeElement === button || document.activeElement === document.body),
    });
  };

  return (
    <Row
      pill={<span className={cn(pillClass, "text-destructive")}>Certificate failed</span>}
      since={since}
    >
      <p className="m-0 min-w-0 flex-1 max-sm:w-full">
        <Link to={domainsPath} className="font-semibold hover:underline">
          {app.name}
        </Link>{" "}
        couldn't get a Certificate for <span className="font-mono text-code">{d.hostname}</span>.
        {problem?.kind === "dns" && (
          <>
            {" "}
            <Link to={`${domainsPath}#dns-target`}>Check the expected DNS target</Link> before
            retrying.
          </>
        )}
        {problem?.kind === "rate-limit" &&
          " The Certificate authority is rate-limiting requests. Wait for its automatic retry."}
        {problem?.kind === "http" &&
          d.certificate_authority !== AuthorityCloudflareOriginCA &&
          " Check that the Node serving this App accepts HTTP on port 80 before retrying."}
        {d.certificate.error && (
          <span className="block font-mono text-code [overflow-wrap:anywhere] text-muted-foreground">
            {d.certificate.error}
          </span>
        )}
      </p>
      {!since && problem?.kind !== "rate-limit" && (
        <button
          type="button"
          aria-label={`${retry.isPending ? "Retrying Certificate" : "Retry Certificate"}: ${d.hostname}`}
          aria-disabled={retry.isPending}
          onClick={(event) => void startRetry(event.currentTarget)}
          className={buttonClass.small}
        >
          {retry.isPending && <Spinner />}
          {retry.isPending ? "Retrying…" : "Retry Certificate"}
        </button>
      )}
      {retry.error && (
        <p role="alert" className="m-0 basis-full text-meta text-destructive">
          Couldn't retry the Certificate: {retry.error.message}
        </p>
      )}
    </Row>
  );
}
