import { useRef, useState, type FormEvent } from "react";
import { Link } from "react-router";
import {
  useDashboardDomain,
  useRemoveDashboardDomain,
  useRetryDashboardCertificate,
  useSetDashboardDomain,
} from "@/api/dashboard-domain";
import { CertificateFailed, CertificateIssued, CertificatePending } from "@/api/generated/domain";
import type { DashboardDomain } from "@/api/generated/httpapi";
import { Modal } from "@/components/dialog";
import { CertificateBadge } from "@/components/domain-badges";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  FormAlert,
  inputClass,
} from "@/components/form";
import { Spinner } from "@/components/spinner";
import { Time } from "@/components/time";
import { docs } from "@/lib/docs";
import { explainCertificateError } from "@/lib/explain";
import { cn } from "@/lib/utils";
import { useSettingsDraft } from "@/settings/SettingsDraftGuard";
import { Reading, SettingsSection } from "@/settings/SettingsSection";

/**
 * The Dashboard Domain: the one public hostname the Dashboard is served
 * at over HTTPS, with a Let's Encrypt Certificate. Shows it with its
 * Certificate's status, then sets it, or changes or removes it. Changing or
 * removing a set hostname always asks first: it stops serving the
 * Dashboard at once, and GitHub Connections sending pushes to it get none.
 */
export function DashboardDomainPanel() {
  const query = useDashboardDomain();
  const current = query.data;
  const save = useSetDashboardDomain();
  const remove = useRemoveDashboardDomain();
  const [editing, setEditing] = useState(false);
  const [hostname, setHostname] = useState("");
  // The change waiting for the Admin's yes: a hostname, or null to remove.
  const [asking, setAsking] = useState<string | null | undefined>(undefined);
  const form = useRef<HTMLFormElement>(null);
  const { byField, other } = errorsFor(save.error, ["hostname"]);
  const set = !!current?.hostname;
  useSettingsDraft("dashboard-domain", hostname !== "");

  function apply(next: string | null) {
    if (next === null) remove.mutate();
    else
      save.mutate(
        { hostname: next },
        {
          onSuccess: () => {
            setHostname("");
            setEditing(false);
          },
          onError: (err) => focusFieldOf(form.current, err),
        },
      );
  }

  function change(next: string | null) {
    save.reset();
    remove.reset();
    const wanted = next?.trim().toLowerCase();
    // An empty or unchanged hostname goes straight to the server's check.
    if (set && (next === null || (wanted && wanted !== current?.hostname))) setAsking(next);
    else apply(next);
  }

  function submit(event: FormEvent) {
    event.preventDefault();
    change(hostname);
  }

  function cancel() {
    save.reset();
    setHostname("");
    setEditing(false);
  }

  return (
    <SettingsSection
      id="dashboard-domain"
      title="Dashboard Domain"
      description={
        <p>
          A public hostname for the Dashboard, served over HTTPS with a Let's Encrypt Certificate.
          The Dashboard stays reachable at this Node's address too.
        </p>
      }
      learn={{ href: docs.dashboardDomain, label: "How the Dashboard Domain works" }}
      api="/api/v1/dashboard-domain"
    >
      {!current ? (
        <Reading query={query} what="the Dashboard Domain" />
      ) : (
        <>
          <div className="grid gap-3 px-4 py-3 text-meta">
            <CurrentDomain d={current} />
            {current.stranded_connections.length > 0 && <Stranded d={current} />}
            {(save.isSuccess || remove.isSuccess) && !editing && (
              <p role="status" className="m-0 text-muted-foreground">
                {remove.isSuccess ? "Dashboard Domain removed." : "Dashboard hostname saved."}
              </p>
            )}
            {remove.error && (
              <p role="alert" className="m-0 text-destructive">
                Couldn't remove the Dashboard Domain: {remove.error.message}
              </p>
            )}
            {set && !editing && (
              <div className="flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  onClick={() => {
                    save.reset();
                    remove.reset();
                    setEditing(true);
                  }}
                  className={buttonClass.secondary}
                >
                  Change hostname
                </button>
                <button
                  type="button"
                  disabled={remove.isPending}
                  onClick={() => change(null)}
                  aria-label="Remove Dashboard Domain"
                  className={cn(buttonClass.danger, "ms-auto")}
                >
                  {remove.isPending && <Spinner />}
                  Remove
                </button>
              </div>
            )}
          </div>
          {(!set || editing) && (
            <form ref={form} noValidate onSubmit={submit} className="grid gap-3 border-t px-4 py-3">
              {other && <FormAlert>{other}</FormAlert>}
              <Field
                label={set ? "New hostname" : "Hostname"}
                error={byField.hostname}
                hint={
                  current.public_ip ? (
                    <>
                      Point its DNS A record at{" "}
                      <span className="font-mono text-code">{current.public_ip}</span>, this Node's
                      Public IP, before you save.
                    </>
                  ) : (
                    "Point its DNS at this Node's Public IP before you save."
                  )
                }
              >
                {(c) => (
                  <input
                    {...c}
                    name="hostname"
                    value={hostname}
                    onChange={(e) => setHostname(e.target.value)}
                    placeholder="pantalan.example.com"
                    autoComplete="off"
                    spellCheck={false}
                    autoFocus={editing}
                    className={cn(inputClass, "font-mono")}
                  />
                )}
              </Field>
              <div className="flex flex-wrap gap-2">
                <button type="submit" disabled={save.isPending} className={buttonClass.primary}>
                  {save.isPending && <Spinner />}
                  {set ? "Change" : "Set"}
                </button>
                {editing && (
                  <button type="button" onClick={cancel} className={buttonClass.secondary}>
                    Cancel
                  </button>
                )}
              </div>
            </form>
          )}
          <ConfirmChange
            d={current}
            next={asking}
            onClose={() => setAsking(undefined)}
            onConfirm={(next) => {
              setAsking(undefined);
              apply(next);
            }}
          />
        </>
      )}
    </SettingsSection>
  );
}

/** The Dashboard Domain set now, its Certificate, and a retry when it failed. */
function CurrentDomain({ d }: { d: DashboardDomain }) {
  const retry = useRetryDashboardCertificate();
  if (!d.hostname) {
    return <p className="m-0 text-foreground">No Dashboard Domain is set.</p>;
  }
  const error = d.certificate.error;
  return (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-foreground">
      {d.certificate.status === CertificateIssued ? (
        <a href={`https://${d.hostname}`} className="link font-mono [overflow-wrap:anywhere]">
          {d.hostname}
        </a>
      ) : (
        <span className="font-mono [overflow-wrap:anywhere]">{d.hostname}</span>
      )}
      <span role="status">
        <CertificateBadge certificate={d.certificate} staging={false} />
      </span>
      {d.certificate.status === CertificatePending && (
        <span className="basis-full text-muted-foreground">
          Usually under a minute. Plain HTTP there is already sent to HTTPS.
        </span>
      )}
      {d.certificate.status === CertificateFailed && (
        <span className="flex basis-full flex-wrap items-center gap-x-2 gap-y-1 text-destructive">
          {explainCertificateError(error) && (
            <span className="basis-full font-medium">{explainCertificateError(error)}</span>
          )}
          <span className="font-mono text-code [overflow-wrap:anywhere]">{error}</span>
          {d.certificate.next_retry_at && (
            <span className="text-muted-foreground">
              Next retry <Time at={d.certificate.next_retry_at} />
            </span>
          )}
          <button
            type="button"
            disabled={retry.isPending}
            onClick={() => retry.mutate()}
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
  );
}

/** The GitHub Connections whose pushes still go to a hostname the Dashboard Domain had. */
function Stranded({ d }: { d: DashboardDomain }) {
  return (
    <div className="rounded-sm bg-destructive-soft px-3 py-2.5">
      <p className="m-0 text-destructive">
        These GitHub Connections send their pushes to a hostname that is no longer the Dashboard
        Domain, so they get none until moved:
      </p>
      <ul className="my-1 pl-5">
        {d.stranded_connections.map((c) => (
          <li key={c.id}>
            {c.account_name}{" "}
            <span className="font-mono text-code [overflow-wrap:anywhere]">{c.webhook_url}</span>
          </li>
        ))}
      </ul>
      <p className="m-0">
        Open <Link to="/github-connections">GitHub Connections</Link> on the address to send pushes
        to, and choose “Send pushes here” for each.
      </p>
    </div>
  );
}

/**
 * Asks before changing or removing the Dashboard Domain, which stops
 * serving the Dashboard at once: says where it stays reachable, and when
 * the browser is on it, that this page stops answering. `next` is the new
 * hostname, null to remove, undefined while nothing is asked.
 */
function ConfirmChange({
  d,
  next,
  onClose,
  onConfirm,
}: {
  d: DashboardDomain;
  next: string | null | undefined;
  onClose: () => void;
  onConfirm: (next: string | null) => void;
}) {
  const cancel = useRef<HTMLButtonElement>(null);
  const address = d.public_ip
    ? `https://${d.public_ip.includes(":") ? `[${d.public_ip}]` : d.public_ip}:${d.dashboard_port}`
    : null;
  const moved = next?.trim().toLowerCase();
  const browsingOnIt = window.location.hostname === d.hostname;
  const mono = (s: string) => (
    <span className="font-mono text-code [overflow-wrap:anywhere]">{s}</span>
  );
  return (
    <Modal
      open={next !== undefined}
      onClose={onClose}
      width="sm"
      described
      lazy
      initialFocus={cancel}
    >
      {({ titleId, descriptionId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold [overflow-wrap:anywhere]">
            {next === null ? `Remove ${d.hostname}?` : `Move the Dashboard off ${d.hostname}?`}
          </h2>
          <div id={descriptionId} className="grid gap-2 text-meta">
            <p className="m-0">
              {browsingOnIt && "You're using this address now. "}
              The Dashboard stops answering at {mono(d.hostname)} at once.
            </p>
            {address ? (
              <p className="m-0">
                Before you continue, open the Dashboard on this Node in a new tab:{" "}
                <a
                  href={address}
                  target="_blank"
                  rel="noreferrer"
                  className="link font-mono text-code [overflow-wrap:anywhere]"
                >
                  {address}
                </a>
                . If your browser warns about the Certificate, compare its fingerprint with the one
                printed by the installer.
              </p>
            ) : (
              <p className="m-0">
                Pantalan doesn’t know this Node’s Public IP. Before you continue, find the Node’s
                address and make sure you can open the Dashboard over HTTPS on port{" "}
                {mono(d.dashboard_port)}.
              </p>
            )}
            {moved && (
              <p className="m-0">
                Keep using the Node address until the Certificate for {mono(moved)} is ready.
              </p>
            )}
            <p className="m-0">
              GitHub Connections that send their pushes to {mono(d.hostname)} get none until moved.
            </p>
          </div>
          <div className="flex justify-end gap-2">
            <button ref={cancel} type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button
              type="button"
              onClick={() => onConfirm(next ?? null)}
              className={buttonClass.dangerConfirm}
            >
              {next === null ? "Remove" : "Change"}
            </button>
          </div>
        </div>
      )}
    </Modal>
  );
}
