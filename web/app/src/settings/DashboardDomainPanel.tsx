import { useRef, useState, type FormEvent } from "react";
import { Link } from "react-router";
import {
  useDashboardDomain,
  useRemoveDashboardDomain,
  useRetryDashboardCertificate,
  useSetDashboardDomain,
} from "@/api/dashboard-domain";
import { CertificateFailed, CertificatePending } from "@/api/generated/domain";
import type { DashboardDomain } from "@/api/generated/httpapi";
import { CertificateBadge } from "@/apps/Domains";
import { Modal } from "@/components/dialog";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  FormAlert,
  inputClass,
} from "@/components/form";
import { Panel } from "@/components/panel";
import { Spinner } from "@/components/spinner";
import { Time } from "@/components/time";
import { explainCertificateError } from "@/lib/explain";
import { cn } from "@/lib/utils";

/**
 * The Dashboard Domain: the one public hostname the Dashboard is served
 * at over HTTPS, with a Let's Encrypt Certificate. Sets, changes and
 * removes it, with its Certificate's status and the DNS record it needs.
 * Changing or removing the hostname the browser is on asks first: the
 * page stops answering there.
 */
export function DashboardDomainPanel() {
  const current = useDashboardDomain().data;
  const save = useSetDashboardDomain();
  const remove = useRemoveDashboardDomain();
  const [hostname, setHostname] = useState("");
  // The change waiting for the Admin's yes: a hostname, or null to remove.
  const [asking, setAsking] = useState<string | null | undefined>(undefined);
  const form = useRef<HTMLFormElement>(null);
  const { byField, other } = errorsFor(save.error, ["hostname"]);
  const browsingOnIt = !!current?.hostname && window.location.hostname === current.hostname;

  function apply(next: string | null) {
    if (next === null) remove.mutate();
    else
      save.mutate(
        { hostname: next },
        { onSuccess: () => setHostname(""), onError: (err) => focusFieldOf(form.current, err) },
      );
  }

  function change(next: string | null) {
    save.reset();
    remove.reset();
    if (browsingOnIt) setAsking(next);
    else apply(next);
  }

  function submit(event: FormEvent) {
    event.preventDefault();
    change(hostname);
  }

  return (
    <Panel
      title="Dashboard Domain"
      action={
        current?.hostname && (
          <button
            type="button"
            disabled={remove.isPending}
            onClick={() => change(null)}
            className={buttonClass.secondary}
          >
            {remove.isPending && <Spinner className="mr-2" />}
            Remove
          </button>
        )
      }
    >
      <div className="grid gap-1 border-b px-4 py-3 text-meta text-muted-foreground">
        <p className="m-0">
          A public hostname for the Dashboard, served over HTTPS with a Let's Encrypt Certificate.
          The Dashboard stays reachable at this Node's address too.
        </p>
        {current && <CurrentDomain d={current} />}
        {remove.error && (
          <p role="alert" className="m-0 text-destructive">
            Couldn't remove the Dashboard Domain: {remove.error.message}
          </p>
        )}
      </div>
      <form ref={form} noValidate onSubmit={submit} className="grid gap-3 px-4 py-3">
        {other && <FormAlert>{other}</FormAlert>}
        <Field
          label={current?.hostname ? "New hostname" : "Hostname"}
          error={byField.hostname}
          hint={
            current?.public_ip
              ? `Point its DNS A record at ${current.public_ip}, this Node's Public IP, before you save.`
              : "Point its DNS at this Node's Public IP before you save."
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
              className={cn(inputClass, "font-mono")}
            />
          )}
        </Field>
        <div>
          <button type="submit" disabled={save.isPending} className={buttonClass.primary}>
            {save.isPending && <Spinner />}
            {current?.hostname ? "Change" : "Set"}
          </button>
        </div>
      </form>
      {current && current.stranded_connections.length > 0 && <Stranded d={current} />}
      {current && (
        <ConfirmLeaving
          d={current}
          next={asking}
          onClose={() => setAsking(undefined)}
          onConfirm={(next) => {
            setAsking(undefined);
            apply(next);
          }}
        />
      )}
    </Panel>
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
      <a href={`https://${d.hostname}`} className="font-mono text-primary">
        {d.hostname}
      </a>
      <CertificateBadge certificate={d.certificate} staging={false} />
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
    <div role="alert" className="mx-4 mb-3 rounded-sm bg-destructive-soft px-3 py-2.5 text-meta">
      <p className="m-0 text-destructive">
        These GitHub Connections send their pushes to a hostname that is no longer the Dashboard
        Domain, so they get none until moved:
      </p>
      <ul className="my-1 pl-5">
        {d.stranded_connections.map((c) => (
          <li key={c.id}>
            {c.account_name} <span className="font-mono text-code">{c.webhook_url}</span>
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
 * Asks before changing or removing the hostname the browser is on, which
 * stops answering at once. `next` is the new hostname, null to remove,
 * undefined while nothing is asked.
 */
function ConfirmLeaving({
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
    : `this Node's address on port ${d.dashboard_port}`;
  const elsewhere = next ? `${address} or https://${next.trim().toLowerCase()}` : address;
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
          <h2 id={titleId} className="m-0 text-base font-semibold">
            {next === null ? `Remove ${d.hostname}?` : `Move the Dashboard off ${d.hostname}?`}
          </h2>
          <p id={descriptionId} className="m-0 text-meta">
            You're using the Dashboard at {d.hostname}, which stops answering at once. Open the
            Dashboard at {elsewhere} afterwards.
          </p>
          <div className="flex justify-end gap-2">
            <button ref={cancel} type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button
              type="button"
              onClick={() => onConfirm(next ?? null)}
              className={cn(buttonClass.primary, "bg-destructive")}
            >
              {next === null ? "Remove" : "Change"}
            </button>
          </div>
        </div>
      )}
    </Modal>
  );
}
