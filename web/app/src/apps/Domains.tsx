import { useId, useRef, useState, type FormEvent, type ReactNode } from "react";
import { ArrowRight, Box, ChevronDown, ExternalLink, Globe, Trash2 } from "lucide-react";
import { idle, pillClass, spinning } from "@/apps/DeploymentStatus";
import {
  AuthorityCloudflareOriginCA,
  AuthorityLetsEncrypt,
  AuthorityLetsEncryptStaging,
  AuthorityNone,
  CertificateFailed,
  CertificateIssued,
  CertificatePending,
  CloudflareSSLEdit,
  DNSRecordConflict,
  DNSRecordFailed,
  DNSRecordManaged,
  SSLModeStrict,
  SSLModeUnchecked,
  type Certificate,
  type DNSRecordStatus,
  type Domain,
} from "@/api/generated/domain";
import type { AddDomainRequest, App, UpdateDomainRequest } from "@/api/generated/httpapi";
import {
  useAddDomain,
  useRemoveDomain,
  useReplaceDNSRecord,
  useRetryCertificate,
  useUpdateDomain,
} from "@/api/domains";
import { ApiError } from "@/api/client";
import { useCloudflareConnection } from "@/api/cloudflare";
import { CopyButton } from "@/components/copy-button";
import { Pick } from "@/components/pick";
import { Dialog, Modal } from "@/components/dialog";
import { Panel } from "@/components/panel";
import { Spinner } from "@/components/spinner";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  FormAlert,
  inputClass,
  type FieldControl,
} from "@/components/form";
import { formatUTCDate } from "@/lib/format";
import { explainCertificateError } from "@/lib/explain";
import { docs } from "@/lib/docs";
import { Time } from "@/components/time";
import { cn } from "@/lib/utils";

/**
 * How an App is reached from outside: its oldest serving Domain that's
 * on as a link, with "+N" for its other serving ones that are on, "Off"
 * when it has Domains but none of them is on, or "Private" when it has
 * none. Links use https:// once the Domain has a Certificate.
 */
export function DomainLink({
  app,
  className,
  icon = false,
}: {
  app: Pick<App, "domains">;
  className?: string;
  icon?: boolean;
}) {
  const [first, ...others] = app.domains.filter((d) => !d.redirect_to && d.enabled);
  if (!first)
    return (
      <span
        className="text-muted-foreground"
        title={
          app.domains.length > 0
            ? "Every Domain is off"
            : "No Domain: only Apps in its Project reach it"
        }
      >
        {app.domains.length > 0 ? "Off" : "Private"}
      </span>
    );
  return (
    <span className="inline-flex min-w-0 items-baseline gap-1.5">
      <a
        href={urlOf(first)}
        target="_blank"
        rel="noreferrer"
        className={cn("link inline-flex min-w-0 items-center gap-1 max-sm:min-h-6", className)}
      >
        <span className="truncate font-mono text-code">{first.hostname}</span>
        {icon && <ExternalLink aria-hidden className="size-3.5 shrink-0" />}
      </a>
      {others.length > 0 && (
        <span title={others.map((d) => d.hostname).join(", ")} className="text-muted-foreground">
          +{others.length}
        </span>
      )}
    </span>
  );
}

// The proxy sends plain HTTP on a Domain with a Certificate to HTTPS: one
// is served, whatever the status, while it has an expiry.
export const urlOf = (d: Domain) =>
  `${d.certificate.expires_at ? "https" : "http"}://${d.hostname}`;

type Route = "serve" | "redirect" | "off";
const routeOf = (d: Domain): Route => (!d.enabled ? "off" : d.redirect_to ? "redirect" : "serve");

// Each route's look, the same on the map's pills and wires and in the
// list. Routing is wayfinding, not a state, so no signal colour: Beacon
// Blue for serving, Fog for a redirect, faded Fog for off (One Meaning Rule).
const tone: Record<Route, { dot: string; wire: string; dash?: string }> = {
  serve: {
    dot: "bg-primary",
    wire: "stroke-primary border-primary",
  },
  redirect: {
    dot: "bg-muted-foreground",
    wire: "stroke-muted-foreground border-muted-foreground border-dashed",
    dash: "5 4",
  },
  off: {
    dot: "border border-muted-foreground/60",
    wire: "stroke-muted-foreground/50 border-muted-foreground/50 border-dashed",
    dash: "3 5",
  },
};

/**
 * An App's Domains: a map of where each one goes, then the Domains grouped
 * by who keeps their DNS record (those needing attention, those managed in
 * Cloudflare, those set by hand), oldest first in each. Each has an on/off
 * toggle, serves (to the App's port) or redirects to one of the App's
 * serving Domains, with its Certificate authority and how its Certificate
 * stands, Copy and Remove; a form adds one. A change waits for its row's
 * Save, which says what it does. With no Domain, it says the App is private. When the Node's Public IP is known, it offers a
 * test domain at it. port is the App's, or the one its live Deployment
 * detected; unknown until then.
 */
export function DomainsPanel({ app, port }: { app: App; port?: number }) {
  const add = useAddDomain(app.id);
  const [hostname, setHostname] = useState("");
  const [redirectTo, setRedirectTo] = useState("");
  const form = useRef<HTMLFormElement>(null);
  // An add refused for a DNS record conflict, asking the Admin.
  const [conflict, setConflict] = useState<{ req: AddDomainRequest; message: string }>();
  const { byField, other } = errorsFor(add.error, [
    "hostname",
    "redirect_to",
    "replace_dns_record",
  ]);
  const serving = app.domains.filter((d) => !d.redirect_to).map((d) => d.hostname);
  const [picked, setAuthority] = useState(AuthorityLetsEncrypt);
  const connection = useCloudflareConnection().data?.connection;
  const zone = zoneOf(connection?.zones ?? [], hostname);
  // Cloudflare Origin CA, picked, falls back to Let's Encrypt while the
  // hostname makes it unavailable.
  const authority =
    picked === AuthorityCloudflareOriginCA && originCAUnavailable(connection, hostname)
      ? AuthorityLetsEncrypt
      : picked;

  // sslip.io resolves <name>.<ip>.sslip.io to <ip>, so a test domain at
  // the Public IP of the App's App Node needs no DNS setup.
  const ip = app.serving_public_ip;

  function addDomain(json: AddDomainRequest) {
    add.mutate(json, {
      onSuccess: () => {
        setHostname("");
        setRedirectTo("");
        setAuthority(AuthorityLetsEncrypt);
      },
      onError: (err) =>
        err instanceof ApiError && err.field === "replace_dns_record"
          ? setConflict({ req: json, message: err.message })
          : focusFieldOf(form.current, err),
    });
  }

  function submit(event: FormEvent) {
    event.preventDefault();
    addDomain({
      hostname,
      ...(redirectTo && { redirect_to: redirectTo }),
      certificate_authority: authority,
    });
  }

  const columns = "grid gap-2 sm:grid-cols-[minmax(0,1fr)_1.25rem_minmax(0,15rem)] sm:items-center";

  // The Domains by who keeps their DNS record, those needing attention first.
  const groups = [
    {
      title: "Needs attention",
      domains: app.domains.filter(
        (d) => d.dns_record.status === DNSRecordConflict || d.dns_record.status === DNSRecordFailed,
      ),
      note: "Pantalan couldn't keep these DNS records in Cloudflare. Each row says why.",
    },
    {
      title: "Managed in Cloudflare",
      domains: app.domains.filter((d) => d.dns_record.status === DNSRecordManaged),
      note: `Pantalan keeps their A records pointing at ${ip ? `${ip}, ` : ""}the Public IP of the App Node.`,
    },
    {
      title: "Set by hand",
      domains: app.domains.filter(
        (d) =>
          ![DNSRecordManaged, DNSRecordConflict, DNSRecordFailed].includes(d.dns_record.status),
      ),
      note: `Point their A records at ${ip ? `${ip}, ` : ""}the Public IP of the App Node.`,
    },
  ].filter((g) => g.domains.length > 0);

  return (
    <Panel title="Domains">
      {app.domains.length > 0 ? (
        <div className="grid gap-7 p-4">
          <RouteMap app={app} port={port} />
          {groups.map((g) => (
            <section key={g.title} aria-label={g.title} className="grid gap-1.5">
              <div className="flex items-baseline gap-2">
                <h3 className="m-0 text-sm font-semibold">{g.title}</h3>
                <span className="text-meta text-muted-foreground">{g.domains.length}</span>
              </div>
              <p className="m-0 text-meta text-muted-foreground">{g.note}</p>
              <ul aria-label={g.title} className="m-0 mt-1.5 grid list-none gap-2 p-0">
                {g.domains.map((d) => (
                  <DomainRow
                    key={d.hostname}
                    app={app}
                    domain={d}
                    port={port}
                    targets={serving.filter((h) => h !== d.hostname)}
                    columns={columns}
                  />
                ))}
              </ul>
            </section>
          ))}
        </div>
      ) : (
        <p className="m-0 px-4 py-3 text-muted-foreground">
          No Domains, so the App is private: only Apps in its Project reach it, by its Internal name{" "}
          <span className="font-mono text-code text-foreground">{app.internal_name}</span>.
        </p>
      )}
      <form ref={form} noValidate onSubmit={submit} className="grid gap-3 border-t px-4 py-3.5">
        {other && <FormAlert>{other}</FormAlert>}
        <div className={cn(columns, "sm:items-start")}>
          <HostnameField
            hostname={hostname}
            onChange={setHostname}
            error={byField.hostname}
            inputClassName="h-10"
            hint={
              zone ? (
                <>
                  A bare hostname, such as shop.example.com. Pantalan keeps its DNS{" "}
                  <span className="font-mono">A</span> record, in the Cloudflare zone{" "}
                  <span className="font-mono">{zone}</span>.
                </>
              ) : (
                <>
                  A bare hostname, such as shop.example.com. Point its DNS{" "}
                  <span className="font-mono">A</span> record at{" "}
                  {ip
                    ? `${ip}, the Public IP of the App Node it runs on.`
                    : "the Public IP of the App Node it runs on."}
                </>
              )
            }
          />
          <ArrowRight aria-hidden className="mt-8.5 hidden size-5 text-muted-foreground sm:block" />
          <Field label="Serve or redirect" error={byField.redirect_to}>
            {(c) => (
              <select
                {...c}
                name="redirect_to"
                value={redirectTo}
                onChange={(e) => setRedirectTo(e.target.value)}
                className={cn(inputClass, "h-10 bg-secondary")}
              >
                <option value="">Serve the App</option>
                {serving.map((h) => (
                  <option key={h} value={h}>
                    Redirect to {h}
                  </option>
                ))}
              </select>
            )}
          </Field>
        </div>
        <div className="sm:max-w-60">
          <Field
            label="Certificate authority"
            hint={
              authority === AuthorityCloudflareOriginCA
                ? "Proxied through Cloudflare, and puts the whole zone on Full (strict)"
                : "DNS only"
            }
          >
            {(c) => (
              <select
                {...c}
                name="certificate_authority"
                value={authority}
                onChange={(e) => setAuthority(e.target.value)}
                className={cn(inputClass, "h-10 bg-secondary")}
              >
                <AuthorityOptions originCA={originCAUnavailable(connection, hostname)} />
              </select>
            )}
          </Field>
        </div>
        <div className="flex flex-wrap gap-2">
          <button type="submit" disabled={add.isPending} className={buttonClass.primary}>
            {add.isPending && <Spinner />}
            Add Domain
          </button>
          {ip && (
            <button
              type="button"
              disabled={add.isPending}
              onClick={() =>
                // Staging: a throwaway Domain shouldn't use up Let's Encrypt's rate limits.
                addDomain({
                  hostname: `${app.internal_name}.${ip}.sslip.io`,
                  certificate_authority: AuthorityLetsEncryptStaging,
                })
              }
              className={buttonClass.secondary}
            >
              Use a test domain
            </button>
          )}
        </div>
      </form>
      <ConfirmReplacing
        conflict={conflict}
        onClose={() => setConflict(undefined)}
        onAnswer={(replace) =>
          conflict && addDomain({ ...conflict.req, replace_dns_record: replace })
        }
      />
    </Panel>
  );
}

// The zone picker's option for a hostname in no zone the Cloudflare Connection sees.
const anotherDomain = "Another domain";

/**
 * The hostname of a Domain to add. When the Cloudflare Connection sees
 * zones, it is a subdomain and then one of those zones, picked by search,
 * so Pantalan keeps its DNS record; "Another domain" takes a whole
 * hostname, whose DNS record is set by hand. hint is for that one.
 */
function HostnameField({
  label = "Hostname",
  hostname,
  onChange,
  error,
  hint,
  inputClassName,
}: {
  label?: string;
  hostname: string;
  onChange: (hostname: string) => void;
  error?: string;
  hint: ReactNode;
  inputClassName?: string;
}) {
  const zones = (useCloudflareConnection().data?.connection?.zones ?? []).map((z) => z.name);
  const zoneId = useId();
  // Unset until the Admin picks one: the first zone; "" is another domain.
  const [picked, setPicked] = useState<string>();
  const zone = picked ?? zones[0] ?? "";
  const sub = hostname.endsWith(`.${zone}`) ? hostname.slice(0, -zone.length - 1) : "";
  const input = cn(inputClass, inputClassName, "border-dashed bg-transparent px-4 font-mono");
  const plain = (c: FieldControl, placeholder: string) => (
    <input
      {...c}
      name="hostname"
      value={zone ? sub : hostname}
      onChange={(e) => {
        const v = e.target.value;
        onChange(zone && v ? `${v}.${zone}` : zone ? "" : v);
      }}
      placeholder={placeholder}
      autoComplete="off"
      autoCapitalize="none"
      spellCheck={false}
      className={input}
    />
  );
  return (
    <Field
      label={label}
      error={error}
      hint={
        zone ? (
          <>
            Pantalan keeps its DNS <span className="font-mono">A</span> record in the Cloudflare
            zone <span className="font-mono">{zone}</span>.
          </>
        ) : (
          hint
        )
      }
    >
      {(c) =>
        zones.length === 0 ? (
          plain(c, "shop.example.com")
        ) : (
          <div className="grid grid-cols-[minmax(0,1fr)_auto_minmax(0,14rem)] items-center gap-1.5">
            {plain(c, zone ? "shop" : "shop.example.com")}
            <span aria-hidden className="font-mono text-muted-foreground">
              {zone && "."}
            </span>
            <div>
              <label htmlFor={zoneId} className="sr-only">
                Cloudflare zone
              </label>
              <Pick
                control={{ id: zoneId }}
                name="zone"
                value={zone || anotherDomain}
                options={[...zones, anotherDomain]}
                listLabel="Cloudflare zones"
                className={cn(inputClassName, "font-mono")}
                onPick={(z) => {
                  const next = z === anotherDomain ? "" : z;
                  setPicked(next);
                  // A subdomain typed carries over to the new zone; another domain keeps the hostname.
                  if (next) onChange(zone && sub ? `${sub}.${next}` : "");
                }}
              />
            </div>
          </div>
        )
      }
    </Field>
  );
}

/**
 * Asks, when adding a Domain whose hostname has DNS records in conflict,
 * whether Pantalan replaces them with its A record or the Admin keeps
 * them and sets the record by hand. Cancel adds nothing.
 */
function ConfirmReplacing({
  conflict,
  onClose,
  onAnswer,
}: {
  conflict?: { req: AddDomainRequest; message: string };
  onClose: () => void;
  onAnswer: (replace: boolean) => void;
}) {
  const cancel = useRef<HTMLButtonElement>(null);
  return (
    <Modal open={!!conflict} onClose={onClose} width="sm" described lazy initialFocus={cancel}>
      {({ titleId, descriptionId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Replace the DNS record of{" "}
            <span className="font-mono">{conflict?.req.hostname.trim().toLowerCase()}</span>?
          </h2>
          <p id={descriptionId} className="m-0 text-meta">
            {conflict?.message} Pantalan can replace it with its own{" "}
            <span className="font-mono">A</span> record at the Public IP of the App Node, or you
            keep it and set the record by hand.
          </p>
          <div className="flex flex-wrap justify-end gap-2">
            <button ref={cancel} type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button
              type="button"
              onClick={() => {
                close();
                onAnswer(false);
              }}
              className={buttonClass.secondary}
            >
              Keep it
            </button>
            <button
              type="button"
              onClick={() => {
                close();
                onAnswer(true);
              }}
              className={buttonClass.primary}
            >
              Replace it
            </button>
          </div>
        </div>
      )}
    </Modal>
  );
}

/**
 * One Domain's row. Turning it off, its Certificate authority and where it
 * goes are held as a draft until Save, which says what the change does, so
 * a stray arrow key or click never changes live routing. A refusal shows
 * in the row, keeping the draft; Cancel drops it.
 */
function DomainRow({
  app,
  domain: d,
  port,
  targets,
  columns,
}: {
  app: App;
  domain: Domain;
  port?: number;
  targets: string[];
  columns: string;
}) {
  const update = useUpdateDomain(app.id);
  const retry = useRetryCertificate(app.id);
  const replace = useReplaceDNSRecord(app.id);
  const originCA = originCAUnavailable(useCloudflareConnection().data?.connection, d.hostname);
  const [draft, setDraft] = useState<UpdateDomainRequest>({});
  const [saved, setSaved] = useState(false);
  const enabled = draft.enabled ?? d.enabled;
  const authority = draft.certificate_authority ?? d.certificate_authority;
  const redirectTo = draft.redirect_to ?? d.redirect_to ?? "";
  // Only what differs from the Domain as saved.
  const changes: UpdateDomainRequest = {
    ...(enabled !== d.enabled && { enabled }),
    ...(authority !== d.certificate_authority && { certificate_authority: authority }),
    ...(redirectTo !== (d.redirect_to ?? "") && { redirect_to: redirectTo }),
  };
  const dirty = Object.keys(changes).length > 0;

  function change(c: UpdateDomainRequest) {
    setSaved(false);
    update.reset();
    setDraft((prev) => ({ ...prev, ...c }));
  }

  function save() {
    update.mutate(
      { hostname: d.hostname, ...changes },
      {
        onSuccess: () => {
          setDraft({});
          setSaved(true);
        },
      },
    );
  }

  return (
    <li className={columns}>
      <div
        className={cn(
          "flex min-h-12 min-w-0 flex-wrap items-center gap-x-2 rounded-md border bg-card py-1 pr-1.5 pl-4",
          // Only the Certificate badge carries colour, so it stands out.
          !enabled && "text-muted-foreground",
        )}
      >
        <Globe aria-hidden className="size-4.5 shrink-0" />
        <a
          href={urlOf(d)}
          target="_blank"
          rel="noreferrer"
          className="ml-1 min-w-[min(100%,12rem)] flex-1 truncate font-mono text-inherit no-underline hover:underline"
        >
          {d.hostname}
        </a>
        {!enabled && <span className="text-meta">Off</span>}
        <DNSRecordBadge status={d.dns_record.status} />
        <CertificateBadge
          certificate={d.certificate}
          staging={d.certificate_authority === AuthorityLetsEncryptStaging}
        />
        <select
          aria-label={`${d.hostname}: Certificate authority`}
          title="Certificate authority"
          value={authority}
          disabled={update.isPending}
          onChange={(e) => change({ certificate_authority: e.target.value })}
          className={cn(inputClass, "h-8 w-auto shrink-0 bg-transparent px-2 py-0 text-meta")}
        >
          <AuthorityOptions originCA={originCA} />
        </select>
        <input
          type="checkbox"
          role="switch"
          aria-label={`${d.hostname} is on`}
          title={enabled ? "Turn off" : "Turn on"}
          checked={enabled}
          disabled={update.isPending}
          onChange={(e) => change({ enabled: e.target.checked })}
          className="relative mx-1.5 h-4.5 w-8 shrink-0 cursor-pointer appearance-none rounded-full bg-muted-foreground/40 outline-none before:absolute before:top-0.5 before:left-0.5 before:size-3.5 before:rounded-full before:bg-card before:transition-transform checked:bg-primary checked:before:translate-x-3.5 focus-visible:ring-3 focus-visible:ring-ring disabled:cursor-default disabled:opacity-60 motion-reduce:before:transition-none"
        />
        <CopyButton text={d.certificate.expires_at ? urlOf(d) : d.hostname} />
        <RemoveDomainButton appId={app.id} hostname={d.hostname} />
        {d.dns_record.status === DNSRecordFailed && (
          <span className="basis-full pb-1 text-meta text-destructive">
            Couldn't keep its DNS record in Cloudflare; Pantalan keeps retrying.{" "}
            <span className="font-mono text-code [overflow-wrap:anywhere]">
              {d.dns_record.error}
            </span>
          </span>
        )}
        {d.dns_record.status === DNSRecordConflict && (
          <span className="flex basis-full flex-wrap items-center gap-x-2 gap-y-1 pb-1 text-meta">
            <span>
              It already has <span className="font-mono text-code">{d.dns_record.conflict}</span>,
              so Pantalan keeps no DNS record for it.
            </span>
            <button
              type="button"
              aria-label={`${replace.isPending ? "Replacing" : "Replace it"}: ${d.hostname}`}
              disabled={replace.isPending}
              onClick={() => replace.mutate(d.hostname)}
              className={buttonClass.small}
            >
              {replace.isPending && <Spinner />}
              {replace.isPending ? "Replacing…" : "Replace it"}
            </button>
            {replace.error && (
              <span role="alert" className="basis-full text-destructive">
                Couldn't replace the DNS record: {replace.error.message}
              </span>
            )}
          </span>
        )}
        {d.cloudflare_ssl_mode === SSLModeUnchecked ? (
          <span className="basis-full pb-1 text-meta text-muted-foreground">
            Couldn't check Cloudflare's SSL mode for this zone; it needs to be Full (strict). Give
            the Cloudflare token Zone Settings Edit so Pantalan can check and set it.
          </span>
        ) : (
          d.cloudflare_ssl_mode &&
          d.cloudflare_ssl_mode !== SSLModeStrict && (
            <span className="basis-full pb-1 text-meta text-warn">
              Cloudflare's SSL mode for this zone is{" "}
              {sslModeNames[d.cloudflare_ssl_mode] ?? d.cloudflare_ssl_mode}, not Full (strict): set
              it in Cloudflare, or visitors may get a redirect loop or an unverified origin.
            </span>
          )
        )}
        {d.certificate.status === CertificatePending && (
          <span className="basis-full pb-1 text-meta text-muted-foreground">
            Usually under a minute. This page updates on its own.
          </span>
        )}
        {d.certificate.status === CertificateFailed && (
          <span className="flex basis-full flex-wrap items-center gap-x-2 gap-y-1 pb-1 text-meta text-destructive">
            {explainCertificateError(d.certificate.error) && (
              <span className="basis-full font-medium">
                {explainCertificateError(d.certificate.error)}
                {explainCertificateError(d.certificate.error)?.includes("port 80") && (
                  <>
                    {" "}
                    <a href={docs.firewall} target="_blank" rel="noreferrer">
                      Learn more
                    </a>
                  </>
                )}
              </span>
            )}
            <span className="font-mono text-code [overflow-wrap:anywhere]">
              {d.certificate.error}
            </span>
            {d.certificate.next_retry_at && (
              <span className="text-muted-foreground">
                Next retry <Time at={d.certificate.next_retry_at} />
              </span>
            )}
            <button
              type="button"
              aria-label={`${retry.isPending ? "Retrying" : "Retry now"}: ${d.hostname}`}
              disabled={retry.isPending}
              onClick={() => retry.mutate(d.hostname)}
              className={buttonClass.small}
            >
              {retry.isPending && <Spinner />}
              {retry.isPending ? "Retrying…" : "Retry now"}
            </button>
            {retry.error && (
              <span role="alert" className="basis-full">
                Couldn't retry the Certificate: {retry.error.message}
              </span>
            )}
          </span>
        )}
      </div>
      <ArrowRight aria-hidden className="hidden size-5 text-muted-foreground sm:block" />
      {/* The select sits invisible over the target, so the target is what's clicked. */}
      <div
        className={cn(
          "relative flex h-12 min-w-0 items-center gap-3 rounded-md bg-secondary px-3.5 focus-within:ring-3 focus-within:ring-ring",
          !enabled && "opacity-60",
        )}
      >
        {redirectTo ? (
          <>
            <Tag>308</Tag>
            <span className="min-w-0 truncate font-mono">{redirectTo}</span>
          </>
        ) : (
          <Port port={port} />
        )}
        <ChevronDown aria-hidden className="ml-auto size-4 shrink-0 text-muted-foreground" />
        <select
          aria-label={`${d.hostname}: serve or redirect`}
          value={redirectTo}
          disabled={update.isPending}
          onChange={(e) => change({ redirect_to: e.target.value })}
          className="absolute inset-0 cursor-pointer opacity-0 disabled:cursor-default"
        >
          <option value="">Serves</option>
          {targets.map((h) => (
            <option key={h} value={h}>
              Redirects to {h}
            </option>
          ))}
        </select>
      </div>
      {dirty && (
        <div
          role="group"
          aria-label={`Unsaved change to ${d.hostname}`}
          className="flex flex-wrap items-center gap-x-3 gap-y-2 rounded-md border border-dashed px-3 py-2 text-meta sm:col-span-3"
        >
          <p className="m-0 min-w-0 flex-1">{effectOf(d.hostname, changes)}</p>
          <span className="flex gap-2">
            <button
              type="button"
              disabled={update.isPending}
              onClick={save}
              className={cn(
                buttonClass.small,
                "border-transparent bg-primary text-primary-foreground enabled:hover:bg-primary enabled:hover:brightness-110",
              )}
            >
              {update.isPending && <Spinner />}
              Save
            </button>
            <button
              type="button"
              disabled={update.isPending}
              onClick={() => {
                update.reset();
                setDraft({});
              }}
              className={buttonClass.small}
            >
              Cancel
            </button>
          </span>
          {update.error && (
            <FormAlert className="basis-full">
              Couldn't change {d.hostname}: {update.error.message}
            </FormAlert>
          )}
        </div>
      )}
      {/* Always there, so screen readers hear it fill. */}
      <p role="status" className="m-0 text-meta text-muted-foreground empty:hidden sm:col-span-3">
        {saved && !dirty ? `Saved: ${d.hostname}` : ""}
      </p>
    </li>
  );
}

/** Cloudflare's SSL modes, as its dashboard names them. */
const sslModeNames: Record<string, string> = {
  off: "Off",
  flexible: "Flexible",
  full: "Full",
  strict: "Full (strict)",
};

/** What saving changes does, in a sentence or two, for the Save strip. */
function effectOf(hostname: string, c: UpdateDomainRequest): string {
  const said: string[] = [];
  if (c.enabled === false) said.push(`${hostname} stops answering.`);
  if (c.enabled === true) said.push(`${hostname} starts answering.`);
  if (c.redirect_to === "") said.push("It serves the App.");
  else if (c.redirect_to) said.push(`It answers with a 308 to ${c.redirect_to}.`);
  if (c.certificate_authority === AuthorityNone)
    said.push("It is served over plain HTTP, with no Certificate.");
  if (c.certificate_authority === AuthorityLetsEncrypt)
    said.push("It gets a Certificate from Let's Encrypt.");
  if (c.certificate_authority === AuthorityLetsEncryptStaging)
    said.push("It gets a staging Certificate, which browsers don't trust.");
  if (c.certificate_authority === AuthorityCloudflareOriginCA)
    said.push(
      "It gets a Cloudflare Origin CA Certificate, and is served to browsers through Cloudflare's proxy. Its whole zone goes on Cloudflare's Full (strict) SSL mode.",
    );
  return said.join(" ");
}

/**
 * How a Domain's Certificate stands; nothing when it gets none. One from
 * Let's Encrypt staging is marked: browsers don't trust it.
 */
export function CertificateBadge({
  certificate,
  staging,
}: {
  certificate: Certificate;
  staging: boolean;
}) {
  // The plain status badge, as every other state on the board.
  const badge = cn(pillClass, "shrink-0");
  switch (certificate.status) {
    case CertificatePending:
      return (
        <span className={cn(badge, spinning, "text-progress")}>
          <Spinner className="size-3" />
          Getting Certificate…
        </span>
      );
    case CertificateIssued:
      return (
        <span className={cn(badge, staging ? "text-warn" : "text-ok")}>
          HTTPS{certificate.expires_at && ` until ${formatUTCDate(certificate.expires_at)}`}
          {staging && ", untrusted by browsers"}
        </span>
      );
    case CertificateFailed:
      return <span className={cn(badge, "text-destructive")}>Certificate failed</span>;
    default:
      return null;
  }
}

/** Who keeps a Domain's DNS record, as a plain status badge. */
export function DNSRecordBadge({ status }: { status: DNSRecordStatus }) {
  const badge = cn(pillClass, "shrink-0");
  switch (status) {
    case DNSRecordManaged:
      return (
        <span className={cn(badge, "text-ok")} title="Pantalan keeps its A record in Cloudflare">
          DNS kept
        </span>
      );
    case DNSRecordFailed:
      return <span className={cn(badge, "text-destructive")}>DNS failed</span>;
    case DNSRecordConflict:
      return <span className={cn(badge, "text-warn")}>DNS conflict</span>;
    default:
      return (
        <span className={cn(badge, idle)} title="You set its DNS record by hand">
          DNS set by hand
        </span>
      );
  }
}

function Tag({ children }: { children: string }) {
  return (
    <span className="shrink-0 rounded-sm bg-foreground/8 px-2 py-0.5 font-mono text-2xs text-muted-foreground">
      {children}
    </span>
  );
}

// The proxy serves only HTTP, so a serving Domain always goes to HTTP on the App's port.
function Port({ port }: { port?: number }) {
  return (
    <>
      <Tag>HTTP</Tag>
      {port ? (
        <span className="font-mono text-base">:{port}</span>
      ) : (
        <span className="truncate text-meta text-muted-foreground">port found on deploy</span>
      )}
    </>
  );
}

/**
 * A Domain's Remove: a dialog to confirm, with Cancel focused. No typed
 * confirmation: a removed Domain can be added back. A refusal shows in it.
 */
function RemoveDomainButton({ appId, hostname }: { appId: string; hostname: string }) {
  const remove = useRemoveDomain(appId);
  const cancel = useRef<HTMLButtonElement>(null);
  return (
    <Dialog
      label={<Trash2 aria-label={`Remove ${hostname}`} className="size-4" />}
      openerClass={cn(buttonClass.icon, "hover:text-destructive")}
      openerTitle="Remove"
      width="sm"
      described
      lazy
      onOpen={() => remove.reset()}
      initialFocus={cancel}
    >
      {({ titleId, descriptionId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Remove {hostname}?
          </h2>
          <p id={descriptionId} className="m-0 text-meta">
            The proxy stops answering for {hostname}. You can add it back later.
          </p>
          {remove.error && (
            <FormAlert>
              Couldn't remove {hostname}: {remove.error.message}
            </FormAlert>
          )}
          <div className="flex justify-end gap-2">
            <button ref={cancel} type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button
              type="button"
              disabled={remove.isPending}
              onClick={() => remove.mutate(hostname, { onSuccess: close })}
              className={buttonClass.dangerConfirm}
            >
              {remove.isPending && <Spinner />}
              {remove.isPending ? "Removing…" : "Remove Domain"}
            </button>
          </div>
        </div>
      )}
    </Dialog>
  );
}

// The map's geometry, in px: a pill row is h-10 plus a 12px gap, and the
// App node is 100 tall (h-13 header, h-12 port row) with its port 76 down.
const pitch = 52;
const nodeHeight = 100;
const portCentre = 76;
const wireWidth = 72;

/**
 * Where each Domain goes, drawn: redirecting Domains on the left, wired to
 * the serving Domains they redirect to, wired to the App and its port.
 * Decoration only: the list below says the same in words.
 */
function RouteMap({ app, port }: { app: App; port?: number }) {
  const redirects = app.domains.filter((d) => d.redirect_to);
  const serving = app.domains.filter((d) => !d.redirect_to);
  const height = Math.max(redirects.length * pitch, serving.length * pitch, 120);
  const nodeTop = (height - nodeHeight) / 2;
  const centre = (n: number, i: number) => (height - n * pitch) / 2 + i * pitch + pitch / 2;
  const toServing = (hostname?: string) =>
    centre(
      serving.length,
      serving.findIndex((s) => s.hostname === hostname),
    );
  return (
    <div
      aria-hidden
      className="hidden overflow-x-auto rounded-lg border bg-background sm:block bg-[radial-gradient(var(--border)_1px,transparent_1.2px)] bg-size-[20px_20px] px-6 py-8"
    >
      <div className="flex w-max" style={{ height }}>
        {redirects.length > 0 && (
          <>
            <Pills domains={redirects} top={(height - redirects.length * pitch) / 2} />
            <Wires
              height={height}
              wires={redirects.map((d, i) => [
                centre(redirects.length, i),
                toServing(d.redirect_to),
                routeOf(d),
              ])}
              label="308"
            />
          </>
        )}
        <Pills domains={serving} top={(height - serving.length * pitch) / 2} />
        <Wires
          height={height}
          wires={serving.map((d, i) => [
            centre(serving.length, i),
            nodeTop + portCentre,
            routeOf(d),
          ])}
        />
        <div
          className="relative h-fit w-72 shrink-0 rounded-lg border bg-card shadow-card"
          style={{ marginTop: nodeTop }}
        >
          <div className="flex h-13 items-center gap-3 border-b px-4 font-semibold">
            <span className="grid size-7 shrink-0 place-items-center rounded-full bg-accent text-primary">
              <Box className="size-4" />
            </span>
            <span className="truncate">{app.name}</span>
            {app.serving_public_ip && (
              <span
                title="The Public IP of its App Node, where DNS A records point"
                className="ml-auto font-mono text-2xs font-normal text-muted-foreground"
              >
                {app.serving_public_ip}
              </span>
            )}
          </div>
          <div className="flex h-12 items-center gap-3 px-4">
            <Port port={port} />
          </div>
          <span className="absolute top-[72px] -left-1 size-2 rounded-full bg-primary" />
        </div>
      </div>
    </div>
  );
}

/** Who keeps a Domain's DNS record, as the map marks it beside the hostname. */
function DNSMark({ status }: { status: DNSRecordStatus }) {
  const [word, tone] =
    status === DNSRecordManaged
      ? ["DNS kept", "text-muted-foreground"]
      : status === DNSRecordConflict
        ? ["DNS conflict", "text-warn"]
        : status === DNSRecordFailed
          ? ["DNS failed", "text-destructive"]
          : ["DNS set by hand", "text-muted-foreground"];
  return (
    <span className={cn("rounded-sm bg-foreground/8 px-1.5 py-0.5 font-sans text-2xs", tone)}>
      {word}
    </span>
  );
}

function Pills({ domains, top }: { domains: Domain[]; top: number }) {
  return (
    <div className="grid h-fit gap-3" style={{ marginTop: top + 6 }}>
      {domains.map((d) => {
        const route = routeOf(d);
        return (
          <div key={d.hostname} className="flex h-10 items-center">
            <span
              className={cn(
                "inline-flex h-10 items-center gap-2.5 rounded-full border bg-card px-4 font-mono text-code whitespace-nowrap",
                route === "off" && "text-muted-foreground",
              )}
            >
              <span className={cn("size-2 rounded-full", tone[route].dot)} />
              {d.hostname}
              <DNSMark status={d.dns_record.status} />
            </span>
            <span className={cn("h-0 min-w-2 flex-1 border-t-[1.5px]", tone[route].wire)} />
          </div>
        );
      })}
    </div>
  );
}

function Wires({
  height,
  wires,
  label,
}: {
  height: number;
  wires: [from: number, to: number, route: Route][];
  label?: string;
}) {
  const mid = wireWidth / 2;
  return (
    <svg width={wireWidth} height={height} className="shrink-0 fill-none">
      {wires.map(([from, to, route], i) => (
        <g key={i}>
          <path
            d={`M0 ${from} C ${mid} ${from}, ${mid} ${to}, ${wireWidth} ${to}`}
            strokeWidth={1.5}
            strokeDasharray={tone[route].dash}
            className={tone[route].wire}
          />
          {label && (
            <text
              x={mid}
              y={(from + to) / 2 - 6}
              textAnchor="middle"
              className="fill-muted-foreground font-mono text-2xs"
            >
              {label}
            </text>
          )}
        </g>
      ))}
    </svg>
  );
}

/**
 * The Certificate authorities to pick from, Cloudflare Origin CA disabled
 * with originCA, the reason it is unavailable, when there is one.
 */
function AuthorityOptions({ originCA }: { originCA: string }) {
  return (
    <>
      <option value={AuthorityNone}>None</option>
      <option value={AuthorityLetsEncrypt}>Let's Encrypt</option>
      <option value={AuthorityLetsEncryptStaging}>Let's Encrypt staging</option>
      <option value={AuthorityCloudflareOriginCA} disabled={!!originCA}>
        {originCA ? `Cloudflare Origin CA: ${originCA}` : "Cloudflare Origin CA"}
      </option>
    </>
  );
}

/**
 * Why Cloudflare Origin CA can't sign for hostname through the Cloudflare
 * Connection (connection), or "" when it can.
 */
function originCAUnavailable(
  connection: { zones: { name: string }[]; missing_permissions: string[] } | null | undefined,
  hostname: string,
) {
  if (!zoneOf(connection?.zones ?? [], hostname))
    return "needs a Cloudflare Connection that sees its zone";
  if (connection?.missing_permissions.includes(CloudflareSSLEdit))
    return "the Cloudflare token lacks SSL and Certificates Edit";
  return "";
}

/**
 * The name of the zone hostname is in, of zones: the longest that is a
 * suffix of it, as Pantalan picks it; "" when none is.
 */
export function zoneOf(zones: { name: string }[], hostname: string) {
  const h = hostname.trim().toLowerCase();
  return zones
    .map((z) => z.name.toLowerCase())
    .filter((name) => h === name || h.endsWith(`.${name}`))
    .reduce((longest, name) => (name.length > longest.length ? name : longest), "");
}
